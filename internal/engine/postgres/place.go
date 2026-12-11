package postgres

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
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
// Every value comes as the hexadecimal digits of its bytes: the person may
// have changed client_encoding (the server would then send the names in that
// encoding) or bytea_output, and hexadecimal digits read the same in every
// client encoding the server offers. The bytes are those of UTF-8, and in a
// database whose encoding is SQL_ASCII the bytes the name holds: there
// convert_to to UTF8 checks the bytes and fails on a name that is not UTF-8
// ("invalid byte sequence"; pg_do_encoding_conversion in
// src/backend/utils/mb/mbutils.c validates what comes from SQL_ASCII), and
// inside a transaction that failure would end the person's transaction (the
// sixth review's G). convert_to to SQL_ASCII from SQL_ASCII converts and
// checks nothing. Operators are looked up in the search path too, so they are
// named with OPERATOR(pg_catalog.…) ("Operator Invocation"), and the CASE
// that picks the encoding is a searched CASE: the simple form, CASE x WHEN y,
// compares with an "=" looked up in the search path.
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
const placeQuery = `SELECT pg_catalog.encode(pg_catalog.convert_to(pg_catalog.current_database(), ` + nameEncoding + `), 'hex'),
pg_catalog.encode(pg_catalog.convert_to(current_user, ` + nameEncoding + `), 'hex'),
CASE WHEN pg_catalog.pg_my_temp_schema() OPERATOR(pg_catalog.=) 0::pg_catalog.oid
 AND pg_catalog.strpos(pg_catalog.lower(pg_catalog.current_setting('search_path')), 'pg_temp') OPERATOR(pg_catalog.>) 0
 THEN 'pending'
 ELSE pg_catalog.encode(pg_catalog.convert_to(pg_catalog.array_to_json(pg_catalog.current_schemas(true))::pg_catalog.text, ` + nameEncoding + `), 'hex') END,
CASE WHEN pg_catalog.pg_my_temp_schema() OPERATOR(pg_catalog.=) 0::pg_catalog.oid
 AND pg_catalog.strpos(pg_catalog.lower(pg_catalog.current_setting('search_path')), 'pg_temp') OPERATOR(pg_catalog.>) 0
 THEN NULL
 ELSE pg_catalog.encode(pg_catalog.convert_to(pg_catalog.current_schema(), ` + nameEncoding + `), 'hex') END`

// nameEncoding is the encoding placeQuery asks names in: UTF8, and SQL_ASCII
// in a database whose encoding is SQL_ASCII.
const nameEncoding = `CASE WHEN pg_catalog.current_setting('server_encoding') OPERATOR(pg_catalog.=) 'SQL_ASCII' ` +
	`THEN 'SQL_ASCII' ELSE 'UTF8' END`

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
// The question is one query by the simple protocol (inside a transaction, a
// lone Sync, the round trip Run makes before every statement there, and one
// query more before it: isolationText, two SHOWs). It reads no table, writes nothing, makes no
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
//     transaction it asks the server only isolationText, which takes no
//     snapshot, and answers CodeNotNow.
//   - Inside a READ COMMITTED (or READ UNCOMMITTED) transaction the question
//     is a query of the transaction, and may be its first. After it the
//     server refuses what must come before any query of a transaction:
//     SET TRANSACTION ISOLATION LEVEL ("must be called before any query")
//     and SET TRANSACTION READ WRITE in a transaction begun READ ONLY
//     ("SET TRANSACTION": "cannot be ... after first query"; the sixth
//     review's E, TestEAPlaceIsTheTransactionsFirstQuery). The person sets
//     those right after BEGIN, or in BEGIN itself, before asking.
//   - Inside a transaction whose statements have a time limit
//     (statement_timeout) shorter than engine.PlaceTimeout, the question is
//     not asked and Place answers CodeNotNow: stopped by that limit, the
//     question would fail, and a failed statement ends the transaction. The
//     server offers no way to spare a statement of the limit ("Abort any
//     statement that takes more than the specified amount of time",
//     statement_timeout, "Client Connection Defaults"), and the driver cannot
//     learn the limit without a statement (it is not among the settings the
//     server reports by itself, "ParameterStatus"): isolationText, two SHOWs,
//     runs under it. Stopped, it fails the person's transaction: under the
//     shortest limit there is, 1 ms, that happens rarely (the count is
//     logged by TestHTinyTimeLimitsInATransaction), and it is a known limit.
//     Place then answers CodeTimeLimit, with the server's own words and
//     SQLSTATE 57014, never CodeNotNow: the place is not known, and the
//     transaction is failed, which not-now would deny (placeWrap). The
//     limit's timer can also fire after the SHOWs have answered and before
//     the server disarms it; the server then raises the cancel at its next
//     read (syncRoundTrip). So before it answers not-now for a short limit,
//     Place takes one more lone Sync, on which such a cancel is raised: it
//     answers not-now only when the transaction is still whole after it,
//     and CodeTimeLimit otherwise.
//     Run's own round trip in a transaction, a lone Sync, starts no
//     statement and runs under no limit (syncRoundTrip). lock_timeout holds
//     only for waits on a lock, which neither takes. idle_in_transaction_session_timeout
//     and transaction_timeout end the session by themselves, whatever the
//     driver asks.
//   - In a failed transaction the server refuses every query but the end of
//     the transaction ("Message Flow", "Simple Query": "current transaction
//     is aborted"), so Place answers CodeNotNow without asking.
//   - The context is honoured, bounded by engine.PlaceTimeout. Should it end
//     in the very moment the server runs the question inside a transaction,
//     the server's cancel ends the question with an error, and like any
//     failed statement that marks the person's transaction failed; the
//     person's next statement then says so. A cancel that arrives while the
//     server waits for a message is ignored by the server.
//   - A server that does not answer within the bound at all costs the
//     console its connection: when the context ends the library sends the
//     server a cancel request, and when the server has not answered five
//     seconds later it gives the connection up (driver.go,
//     CancelRequestContextWatcherHandler with DeadlineDelay), and with it the
//     server ends an open transaction. Place answers CodeTimeLimit, and every
//     later call errConsoleLost (TestFALostConsoleSaysSo).
func (c *console) Place(ctx context.Context) (engine.Place, error) {
	if !c.run.TryLock() {
		return engine.Place{}, notNow("a statement of this console is running, or its result is still open")
	}
	defer c.run.Unlock()
	if c.conn.IsClosed() {
		return engine.Place{}, errConsoleLost
	}
	ctx, cancel := context.WithTimeout(ctx, engine.PlaceTimeout)
	defer cancel()
	defer c.note()

	switch c.conn.TxStatus() {
	case 'E':
		return engine.Place{}, notNow("the console's transaction has failed; the server answers nothing but its end (ROLLBACK)")
	case 'T':
		// First Run's own round trip, a lone Sync (syncRoundTrip): a cancel
		// that the time limit of the person's last statement left for the
		// server's next read is raised on it, and not on the question, whose
		// answer would then be read out of step.
		if err := syncRoundTrip(ctx, c.conn); err != nil {
			return engine.Place{}, c.placeWrap(ctx, err)
		}
		if c.conn.TxStatus() != 'T' {
			return engine.Place{}, notNow("the console's transaction has failed; the server answers nothing but its end (ROLLBACK)")
		}
		results, err := c.conn.Exec(ctx, isolationText).ReadAll()
		if err != nil {
			return engine.Place{}, c.placeWrap(ctx, err)
		}
		if len(results) != 2 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 1 ||
			len(results[1].Rows) != 1 || len(results[1].Rows[0]) != 1 {
			return engine.Place{}, notNow("the server did not say the transaction's isolation level and time limit")
		}
		switch level := string(results[0].Rows[0][0]); level {
		case "read committed", "read uncommitted":
		default:
			return engine.Place{}, notNow("in a transaction of the isolation level " + bound(level) +
				", asking would fix the transaction's snapshot before the person's own statement")
		}
		if limit, ok := duration(string(results[1].Rows[0][0])); !ok || (limit > 0 && limit < engine.PlaceTimeout) {
			// A cancel the SHOWs' timer left for the server's next read is
			// raised here, so that not-now is answered only for a
			// transaction the question left whole.
			if err := syncRoundTrip(ctx, c.conn); err != nil {
				return engine.Place{}, c.placeWrap(ctx, err)
			}
			if c.conn.TxStatus() != 'T' {
				return engine.Place{}, errPlaceTimeLimit
			}
			return engine.Place{}, notNow("the statements of this transaction have a time limit of " + bound(string(results[1].Rows[0][0])) +
				"; a question stopped by it would end the person's transaction")
		}
	}

	results, err := c.conn.Exec(ctx, placeQuery).ReadAll()
	if err != nil {
		return engine.Place{}, c.placeWrap(ctx, err)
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
	if len(search) > engine.MaxSearch {
		return engine.Place{}, notNow(fmt.Sprintf("the search path holds %d schemas, more than the %d a place may name", len(search), engine.MaxSearch))
	}
	for _, name := range search {
		p.Search = append(p.Search, validName(name))
	}
	return p, nil
}

// duration reads a time as SHOW writes a setting in milliseconds: a whole
// number and a unit (ms, s, min, h, d), or 0 ("Parameter Names and Values":
// "Numeric with Unit").
func duration(shown string) (time.Duration, bool) {
	shown = strings.TrimSpace(shown)
	if shown == "0" {
		return 0, true
	}
	i := 0
	for i < len(shown) && shown[i] >= '0' && shown[i] <= '9' {
		i++
	}
	n, err := strconv.ParseInt(shown[:i], 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	unit := map[string]time.Duration{"us": time.Microsecond, "ms": time.Millisecond, "s": time.Second,
		"min": time.Minute, "h": time.Hour, "d": 24 * time.Hour}[shown[i:]]
	if unit == 0 {
		return 0, false
	}
	return time.Duration(n) * unit, true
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

// errPlaceTimeLimit answers a question about the place that the transaction's
// own time limit stopped after its answer had come (Place): the server raised
// the limit's cancel at its next read, and the transaction is failed.
var errPlaceTimeLimit = &engine.Error{Code: engine.CodeTimeLimit, Position: -1,
	Message: "the transaction's statement time limit (statement_timeout) stopped the question about the place; " +
		"the transaction has failed, and the server answers nothing but its end (ROLLBACK)"}

// placeWrap is wrap for Place's own questions: the server's query_canceled
// (57014, "PostgreSQL Error Codes") while Place's context is still alive was
// raised by the person's statement_timeout, not by a request to stop, and is
// engine.CodeTimeLimit, in the server's own words. Inside a transaction the
// transaction is failed then (Place says why).
func (c *console) placeWrap(ctx context.Context, err error) error {
	err = c.s.wrap(ctx, err)
	var e *engine.Error
	if errors.As(err, &e) && e.State == "57014" && ctx.Err() == nil {
		out := *e
		out.Code = engine.CodeTimeLimit
		return &out
	}
	return err
}

func notNow(message string) error {
	return &engine.Error{Code: engine.CodeNotNow, Message: message, Position: -1}
}

// errPlaceNotUTF8 refuses to open a console in a schema whose name is not
// valid UTF-8, on a server of PostgreSQL 18 or later (placeable).
var errPlaceNotUTF8 = &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: "the console cannot be " +
	"opened in this schema: its name is not valid UTF-8, the encoding the console reads and sends, and from " +
	"PostgreSQL 18 the server reports the search path to the client, which it cannot do for this name. Open the " +
	"console in the database and name the schema in the statements"}

// placeable refuses, before anything is sent, a schema a console would put
// first in its search path (searchPathText) when the server, by its version
// as Open read it (server_version), reports search_path to the client and the
// name is not valid in the client's encoding, which is UTF-8 on every console
// when it opens (fill).
//
// "Report search_path changes to the client" (PostgreSQL 18 release notes,
// libpq): the server sends the new value in a ParameterStatus message and
// converts it to the client's encoding ("Message Flow", "Asynchronous
// Operations"). A name that is not valid UTF-8 exists only in a SQL_ASCII
// database, where the server converts nothing but checks what it sends
// ("Character Set Support", SQL_ASCII). On the lab's 18.7 a search path that
// held such a name, set by an expression the server built, sent the server
// into an error it reported without end, each report failing the same check
// again: the backend could not be stopped but by killing it, and the cluster
// went through a crash recovery. The statement is never sent to a server of
// 18 or later.
//
// This driver sends the name as a parameter in the client's encoding, which
// the server checks before it is used (pg_any_to_server in
// src/backend/utils/mb/mbutils.c: from a client of UTF8 to a SQL_ASCII
// database the text is verified as UTF-8), so by that reading the server
// would refuse it with "invalid byte sequence" before setting anything; the
// refusal here does not rest on that. A version that cannot be read is taken
// to be 18 or later. Before 18 the console does what it did: the name is sent,
// and the server answers.
func placeable(version, schema string) error {
	if utf8.ValidString(schema) {
		return nil
	}
	first, _, _ := strings.Cut(version, ".")
	if major, err := strconv.Atoi(first); err == nil && major < 18 {
		return nil
	}
	return errPlaceNotUTF8
}
