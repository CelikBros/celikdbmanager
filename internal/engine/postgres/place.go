package postgres

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// placeQuery asks where an unqualified name would be looked up and made now,
// and as whom ("System Information Functions and Operators", Table "Session
// Information Functions": current_database, current_schema, current_schemas,
// current_user).
//
// Every function and type is named with its schema: the person may put
// pg_catalog after a schema of their own in the search path, and a function
// of the same name and arguments there would then be found first ("Schemas",
// "The System Catalog Schema") and answer for the server. current_user is a
// key word of the grammar, not a function, and cannot be replaced.
//
// Every value comes as the hexadecimal digits of its UTF-8 bytes: the person
// may have changed client_encoding (the server would then send the names in
// that encoding) or bytea_output, and hexadecimal digits read the same in
// every client encoding the server offers. Operators are looked up in the
// search path too, so they are named with OPERATOR(pg_catalog.…) ("Operator
// Invocation").
//
// current_schema() and current_schemas() make the session's temporary schema
// when the search path names pg_temp before any schema that exists and the
// session has none yet (fetch_search_path in src/backend/catalog/namespace.c:
// "If the temp namespace should be first, force it to exist"; seen on the
// lab's 17.12, TestATemporarySchemaIsSearchedFirst). That writes the catalog,
// marks the transaction as one that touched temporary objects (it can then
// not be prepared, "PREPARE TRANSACTION"), and fails without the TEMPORARY
// right. So they are called only when the session has a temporary schema
// (pg_my_temp_schema() is not 0) or the search path does not name pg_temp at
// all; otherwise the query answers "pending" in their place, and Place answers
// CodeNotNow. The test on the name is coarse on purpose: any search path
// whose text holds pg_temp, in any case, counts. CASE evaluates only the
// branch it takes ("Conditional Expressions", CASE), and the functions are
// not immutable, so the planner does not evaluate them beforehand.
const placeQuery = `SELECT pg_catalog.encode(pg_catalog.convert_to(pg_catalog.current_database(), 'UTF8'), 'hex'),
pg_catalog.encode(pg_catalog.convert_to(current_user, 'UTF8'), 'hex'),
CASE WHEN pg_catalog.pg_my_temp_schema() OPERATOR(pg_catalog.=) 0::pg_catalog.oid
 AND pg_catalog.strpos(pg_catalog.lower(pg_catalog.current_setting('search_path')), 'pg_temp') OPERATOR(pg_catalog.>) 0
 THEN 'pending'
 ELSE pg_catalog.encode(pg_catalog.convert_to(pg_catalog.array_to_json(pg_catalog.current_schemas(true))::pg_catalog.text, 'UTF8'), 'hex') END,
CASE WHEN pg_catalog.pg_my_temp_schema() OPERATOR(pg_catalog.=) 0::pg_catalog.oid
 AND pg_catalog.strpos(pg_catalog.lower(pg_catalog.current_setting('search_path')), 'pg_temp') OPERATOR(pg_catalog.>) 0
 THEN NULL
 ELSE pg_catalog.encode(pg_catalog.convert_to(pg_catalog.current_schema(), 'UTF8'), 'hex') END`

// Place reports where a statement run now would run, as the server says.
//
// Path is the database and current_schema(): the first schema of the
// effective search path that exists and that the user may use, which is where
// an object made without a schema goes ("Schemas", "The Schema Search Path").
// When there is none (an empty search path, or one that names only schemas
// that do not exist or may not be used), Path holds the database alone.
//
// Search is the whole effective search path, in the order the server looks a
// table, a type or a view up in, as current_schemas(true) gives it, with Path's
// schema where it stands in it:
//   - "$user" is there as the schema named like the current user when that
//     schema exists, and not at all otherwise;
//   - a schema that does not exist, or that the user may not use, is not
//     there: the server skips it;
//   - pg_catalog is there, first, when the search path does not name it: the
//     server searches it first then;
//   - the session's temporary schema is there under its real name
//     (pg_temp_<n>), first, once the session has made a temporary object and
//     the search path does not name pg_temp; a DROP TABLE t without a schema
//     finds a temporary table t before any other. Named in the search path,
//     it stands where it is named, after pg_catalog unless that is named
//     too, and Path's schema is the temporary schema when it is named first.
//     Before the session has a temporary object it has no temporary schema,
//     and nothing is found there; when the search path then names pg_temp,
//     Place answers CodeNotNow (placeQuery says why). Functions and
//     operators are never looked up in the temporary schema, whatever its
//     place.
//
// User is current_user: the role whose rights are checked now, which SET ROLE
// and SET SESSION AUTHORIZATION change ("SET ROLE": "the current user
// identifier ... is changed").
//
// The question is one query by the simple protocol, the same as the round trip
// Run makes before every statement (inside a transaction, one more:
// SHOW transaction_isolation). It reads no table, writes nothing, makes no
// temporary schema, sends the person no notice, and takes no lock a statement
// could wait for. What it costs:
//   - Like any message of the simple protocol, it ends the unnamed prepared
//     statement ("Message Flow", "Extended Query"); the console's own
//     statements use only that, and the next one makes it again.
//   - Outside a transaction it runs as a transaction of its own, and ends.
//   - Inside a transaction a SELECT takes a snapshot. Under READ COMMITTED
//     each statement takes its own, so nothing stays. Under REPEATABLE READ
//     and SERIALIZABLE the first statement that takes one fixes the snapshot
//     of the whole transaction ("Transaction Isolation"), and the question
//     would fix it earlier than the person's own first statement. The
//     driver cannot tell whether that has happened yet, so in such a
//     transaction it asks the server only "SHOW transaction_isolation", which
//     takes no snapshot, and answers CodeNotNow.
//   - In a failed transaction the server refuses every query but the end of
//     the transaction ("Message Flow", "Simple Query": "current transaction
//     is aborted"), so Place answers CodeNotNow without asking.
//   - The context is honoured, bounded by engine.PlaceTimeout. Should it end
//     in the very moment the server runs the question inside a transaction,
//     the server's cancel ends the question with an error, and like any
//     failed statement that marks the person's transaction failed; the
//     person's next statement then says so. A cancel that arrives while the
//     server waits for a message is ignored by the server.
func (c *console) Place(ctx context.Context) (engine.Place, error) {
	if !c.run.TryLock() {
		return engine.Place{}, notNow("a statement of this console is running, or its result is still open")
	}
	defer c.run.Unlock()
	if c.conn.IsClosed() {
		return engine.Place{}, &engine.Error{Code: engine.CodeConnectionLost, Message: "the console's connection is closed", Position: -1}
	}
	ctx, cancel := context.WithTimeout(ctx, engine.PlaceTimeout)
	defer cancel()
	defer c.note()

	switch c.conn.TxStatus() {
	case 'E':
		return engine.Place{}, notNow("the console's transaction has failed; the server answers nothing but its end (ROLLBACK)")
	case 'T':
		results, err := c.conn.Exec(ctx, "SHOW transaction_isolation").ReadAll()
		if err != nil {
			return engine.Place{}, c.s.wrap(ctx, err)
		}
		if len(results) != 1 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 1 {
			return engine.Place{}, notNow("the server did not say the transaction's isolation level")
		}
		switch level := string(results[0].Rows[0][0]); level {
		case "read committed", "read uncommitted":
		default:
			return engine.Place{}, notNow("in a transaction of the isolation level " + bound(level) +
				", asking would fix the transaction's snapshot before the person's own statement")
		}
	}

	results, err := c.conn.Exec(ctx, placeQuery).ReadAll()
	if err != nil {
		return engine.Place{}, c.s.wrap(ctx, err)
	}
	if len(results) != 1 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 4 {
		return engine.Place{}, &engine.Error{Code: engine.CodeEngine, Message: "the server's answer about the place has an unexpected form", Position: -1}
	}
	row := results[0].Rows[0]
	if string(row[2]) == "pending" {
		return engine.Place{}, notNow("the search path names pg_temp and the session has no temporary schema yet; " +
			"asking the server would make one")
	}
	var values [4]string
	for i, cell := range row {
		if cell == nil {
			continue
		}
		b, err := hex.DecodeString(string(cell))
		if err != nil {
			return engine.Place{}, &engine.Error{Code: engine.CodeEngine, Message: "the server's answer about the place has an unexpected form", Position: -1}
		}
		values[i] = string(b)
	}
	if row[0] == nil || row[1] == nil || row[2] == nil {
		return engine.Place{}, &engine.Error{Code: engine.CodeEngine, Message: "the server did not name the database, the user or the search path", Position: -1}
	}
	p := engine.Place{Path: engine.Path{validName(values[0])}, User: validName(values[1])}
	if row[3] != nil {
		p.Path = append(p.Path, validName(values[3]))
	}
	var search []string
	if err := json.Unmarshal([]byte(values[2]), &search); err != nil {
		return engine.Place{}, &engine.Error{Code: engine.CodeEngine, Message: "the server's search path has an unexpected form", Position: -1}
	}
	for _, name := range search {
		p.Search = append(p.Search, validName(name))
	}
	return p, nil
}

// validName makes a name the server sent valid UTF-8. In a database whose encoding
// is SQL_ASCII a name may hold any bytes ("Character Set Support", SQL_ASCII);
// such a name is shown with U+FFFD in place of each byte that is not UTF-8,
// and it then matches no name of the tree.
func validName(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "�")
}

func notNow(message string) error {
	return &engine.Error{Code: engine.CodeNotNow, Message: message, Position: -1}
}
