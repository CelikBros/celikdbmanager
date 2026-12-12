package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// session is one sign-in. A PostgreSQL connection is bound to one database, so
// the session keeps a small pool per database it has been asked about, all with
// the same user.
//
// Its methods may be called at once (engine.Session). The lock guards the maps
// only: no call holds it while it talks to the server. A pool is made once per
// database (pool), and Close ends every call that runs by ending life, which
// every method's context is bound to (bind).
type session struct {
	settings settings
	// application marks this session's connections in the server's activity
	// list, so that its own statements can be told from the user's others.
	application string
	server      engine.Server
	features    engine.Set

	// life ends when the session is closed; end ends it.
	life context.Context
	end  context.CancelFunc

	mu       sync.Mutex
	closed   bool
	pools    map[string]*poolEntry
	consoles map[*console]struct{}

	// wrote holds the texts its consoles ran as reads that the server
	// refused for writing (readOnlyRun).
	wrote engine.Wrote

	// checksClient is set once Open has read a server version that has
	// client_connection_check_interval (watchClient).
	checksClient atomic.Bool
}

// poolEntry is the pool of one database. The first caller that asks for the
// database makes it, outside the session's lock; a caller that asks while it
// is being made waits for ready, or for its own context.
type poolEntry struct {
	ready chan struct{}
	// pool and err are set before ready is closed, and not changed after.
	pool *pgxpool.Pool
	err  error
	// gaveUp reports that the maker's own context ended before the pool was
	// made: a waiter then makes the pool itself, under its own context,
	// instead of taking the maker's error.
	gaveUp bool
}

func newSession(st settings) *session {
	mark := make([]byte, 6)
	_, _ = rand.Read(mark)
	life, end := context.WithCancelCause(context.Background())
	s := &session{
		settings:    st,
		application: "celikdbmanager-" + hex.EncodeToString(mark),
		life:        life,
		end:         func() { end(errSessionClosed) },
		pools:       make(map[string]*poolEntry),
		consoles:    make(map[*console]struct{}),
	}
	// A connection wanted while every slot of the budget is taken first
	// closes the pools' idle ones.
	st.budget.SetEvict(s.evict)
	return s
}

// errSessionClosed is the cause life ends with. wrap answers an error of work
// that ended by it as errClosed.
var errSessionClosed = errors.New("the session is closed")

// errClosed answers a call made after Close, or one that Close ended.
var errClosed = &engine.Error{Code: engine.CodeConnectionLost, Message: "the session is closed", Position: -1}

// bind returns ctx, ended also when the session is closed, and the function
// that lets it go. Every method of the session runs under it.
//
// Under a budget of connections the call is one piece of work of the budget
// (budget.Bind): the place it takes when it first asks for a pool is given
// back when it is let go.
func (s *session) bind(ctx context.Context) (context.Context, func()) {
	ctx, leave := s.settings.budget.Bind(ctx)
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(s.life, func() { cancel(errSessionClosed) })
	return ctx, func() {
		stop()
		cancel(context.Canceled)
		leave()
	}
}

func (s *session) Server() engine.Server { return s.server }
func (s *session) Features() engine.Set  { return s.features }

func notFound(format string, name string) error {
	return &engine.Error{Code: engine.CodeNotFound, Message: bound(strings.ReplaceAll(format, "%s", strconv.Quote(name))), Position: -1}
}

// pool returns the pool for one database, connecting on first use.
//
// The lock is held only to look at and change the map. Making the pool (a
// sign-in, and a first round trip that proves the connection works) happens
// outside it, so a database that is slow to answer holds up no call to
// another database and no Close. Callers that ask for the same database while
// its pool is made wait for that one pool: two callers never end with two
// pools. A pool that could not be made is not kept; the next caller tries
// again. TestAPoolIsMadeOutsideTheLock shows both with a stand-in server that
// stalls one database's sign-in.
func (s *session) pool(ctx context.Context, database string) (*pgxpool.Pool, error) {
	// A database outside the sign-in's list is refused before anything is
	// sent: a connection belongs to one database, so no work of the
	// session ever reaches another (engine.OpenOptions.Databases).
	if err := s.settings.listed.Check(database); err != nil {
		return nil, err
	}
	// Under a budget, the call takes its place before it uses a connection
	// (budget.Take); it waits for one at most the budget's wait.
	if err := s.settings.budget.Take(ctx); err != nil {
		return nil, s.wrap(ctx, err)
	}
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, errClosed
		}
		e, ok := s.pools[database]
		if !ok {
			e = &poolEntry{ready: make(chan struct{})}
			s.pools[database] = e
			s.mu.Unlock()
			p, err := s.connect(ctx, database)
			s.mu.Lock()
			switch {
			case err != nil:
				e.err, e.gaveUp = err, ctx.Err() != nil
				if s.pools[database] == e {
					delete(s.pools, database)
				}
			case s.closed:
				// Close ran while the pool was made, and did not see it.
				p.Close()
				e.err = errClosed
			default:
				e.pool = p
			}
			s.mu.Unlock()
			close(e.ready)
			return e.pool, e.err
		}
		s.mu.Unlock()
		select {
		case <-e.ready:
		case <-ctx.Done():
			return nil, s.wrap(ctx, ctx.Err())
		}
		if e.err == nil {
			return e.pool, nil
		}
		if !e.gaveUp {
			return nil, e.err
		}
	}
}

// connect makes the pool of one database and proves it with a round trip.
func (s *session) connect(ctx context.Context, database string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(placeholder)
	if err != nil {
		return nil, invalid("the connection settings could not be prepared")
	}
	s.settings.fill(&cfg.ConnConfig.Config, database, s.application)
	cfg.ConnConfig.RuntimeParams["search_path"] = ownSearchPath
	cfg.MaxConns = 4
	b := s.settings.budget
	if b != nil {
		// Each connection of the pool holds a slot of the budget (count);
		// the pool holds no more than the budget.
		cfg.MaxConns = int32(b.Max())
	}
	cfg.BeforeConnect = func(_ context.Context, cc *pgx.ConnConfig) error {
		if b != nil {
			s.settings.count(&cc.Config, nil)
		}
		s.watchClient(&cc.Config)
		if cc.RuntimeParams["client_connection_check_interval"] == "" {
			cc.AfterConnect = s.watchClientLate
		}
		return nil
	}
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 2 * time.Minute
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	if err := p.Ping(ctx); err != nil {
		p.Close()
		return nil, s.wrap(ctx, err)
	}
	// A sign-in that refuses privileged users asks, in every database other
	// than its own (where Open asks privileged), whether the role may call
	// there a function only a superuser may call (privilegedThere). A pool so
	// refused is closed with its connections and not kept: the next caller
	// asks again.
	if s.settings.refuse && database != s.settings.database {
		if err := s.privilegedThere(ctx, held{s: s, p: p}); err != nil {
			p.Close()
			return nil, err
		}
	}
	return p, nil
}

// home is the database the sign-in was made to.
func (s *session) database(path engine.Path) string {
	if len(path) > 0 {
		return path[0]
	}
	return s.settings.database
}

// nameKey is the key a listing is ordered and paged by: the bytes of a name as
// the driver receives them (engine.NameLess), in UTF-8, and in a SQL_ASCII
// database as the bytes it holds (readEncoding). The server compares two
// bytea values byte by byte, the shorter first where one begins the other
// ("Binary String Functions and Operators": bytea's comparison operators;
// byteacmp, src/backend/utils/adt/varlena.c, compares with memcmp and then
// the lengths), which is the order of NameLess. A collation never takes part:
// the name's text order would depend on the database's collation, and the
// comparison of the name type stops at 63 bytes. Proven with names in upper
// case, with quotes and outside ASCII by the conformance suite's paging check
// (bounds).
func nameKey(column string) string {
	return "convert_to(" + column + "::text, " + readEncoding + ")"
}

// relkinds are the values of pg_class.relkind a listing of a schema answers for
// kinds: r a table, p a partitioned table, f a foreign table, v a view, m a
// materialized view, S a sequence ("pg_class", system catalogs). Every one of
// them is a relation, and the names of the relations of one schema are unique
// whatever their kind ("CREATE TABLE": the name "must be distinct from the
// name of any other relation (table, sequence, index, view, materialized view,
// or foreign table) in the same schema"), so one listing pages through all of
// them in one order. A partition (relispartition) is not listed: it belongs
// under its partitioned table, and still opens by its name. Functions and
// procedures share another namespace (pg_proc, unique by name, argument types
// and schema), so they are listed apart (procName); a listing that asks for
// both a relation and a routine is refused (mixed).
func relkinds(kinds []engine.Kind) []string {
	if len(kinds) == 0 {
		return []string{"r", "p", "f", "v", "m", "S"}
	}
	var out []string
	for _, k := range kinds {
		switch k {
		case engine.KindTable:
			out = append(out, "r", "p", "f")
		case engine.KindView:
			out = append(out, "v")
		case KindMaterializedView:
			out = append(out, "m")
		case engine.KindSequence:
			out = append(out, "S")
		}
	}
	return out
}

// routines are the pg_proc.prokind values a listing asks for (prokinds).
func routines(kinds []engine.Kind) []string {
	var out []string
	for _, k := range kinds {
		out = append(out, prokinds(k)...)
	}
	return out
}

var mixed = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "functions and procedures are listed apart from tables, views and sequences: their names are kept apart"}

func wants(kinds []engine.Kind, kind engine.Kind) bool {
	if len(kinds) == 0 {
		return true
	}
	for _, k := range kinds {
		if k == kind {
			return true
		}
	}
	return false
}

func (s *session) List(ctx context.Context, parent engine.Path, after string, kinds ...engine.Kind) (engine.Listing, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(parent); err != nil {
		return engine.Listing{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var out engine.Listing
	if len(parent) > 2 {
		return out, notFound("there is no container inside the schema %s", parent[1])
	}
	pool, err := s.conns(ctx, s.database(parent))
	if err != nil {
		return out, err
	}

	// Every listing asks for one page and one object more (pageCut), after
	// the given name, in the order of nameKey; the comment is asked for one
	// character over its bound (listCut).
	var (
		rows pgx.Rows
		kind engine.Kind
	)
	switch len(parent) {
	case 0:
		if !wants(kinds, engine.KindDatabase) {
			return out, nil
		}
		// Catalog pg_database; has_database_privilege is in "Access
		// Privilege Inquiry Functions".
		kind = engine.KindDatabase
		// A sign-in bound to a list of databases lists only those
		// (listedOnly); $2 is the list, or NULL for none.
		rows, err = pool.Query(ctx, `
			SELECT d.datname::text, 'd', coalesce(left(shobj_description(d.oid, 'pg_database'), `+listCut+`), ''), 0::bigint
			FROM pg_database d
			WHERE d.datallowconn AND NOT d.datistemplate AND has_database_privilege(d.oid, 'CONNECT')
			  AND `+nameKey("d.datname")+` > $1 AND `+listedOnly("d.datname", "$2")+`
			ORDER BY `+nameKey("d.datname")+`
			LIMIT `+pageCut, afterKey(after), s.settings.listed.Names())

	case 1:
		if !wants(kinds, engine.KindSchema) {
			return out, nil
		}
		kind = engine.KindSchema
		rows, err = pool.Query(ctx, `
			SELECT n.nspname::text, 's', coalesce(left(obj_description(n.oid, 'pg_namespace'), `+listCut+`), ''), 0::bigint
			FROM pg_namespace n
			WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
			  AND has_schema_privilege(n.oid, 'USAGE')
			  AND `+nameKey("n.nspname")+` > $1
			ORDER BY `+nameKey("n.nspname")+`
			LIMIT `+pageCut, afterKey(after))

	default:
		var exists bool
		err = pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_namespace WHERE nspname = $1)`, parent[1]).Scan(&exists)
		if err != nil {
			return out, s.wrap(ctx, err)
		}
		if !exists {
			return out, notFound("there is no schema %s", parent[1])
		}
		wanted, procs := relkinds(kinds), routines(kinds)
		switch {
		case len(wanted) > 0 && len(procs) > 0:
			return out, mixed
		case len(procs) > 0:
			// The name is computed for every routine of the schema
			// before the page is taken: pg_proc has no index on it. The
			// page is bounded by the bytes of its names too (procPage):
			// each row comes with the bytes of the names before it
			// (start), and the rows are sent up to the first whose start
			// reaches the bound, which only says that more follow.
			rows, err = pool.Query(ctx, `
				SELECT z.name, z.kind, z.comment, z.start FROM (
				  SELECT y.name, y.kind, y.comment, y.key, y.start, lag(y.start) OVER (ORDER BY y.key) AS before FROM (
				    SELECT x.name, x.kind, x.comment, x.key, coalesce(sum(octet_length(x.key))
				           OVER (ORDER BY x.key ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0)::bigint AS start
				    FROM (
				      SELECT w.name, w.kind, w.comment, `+nameKey("w.name")+` AS key FROM (
				        SELECT `+procName+` AS name, CASE WHEN p.prokind = 'p' THEN 'P' ELSE 'F' END AS kind,
				               coalesce(left(obj_description(p.oid, 'pg_proc'), `+listCut+`), '') AS comment
				        FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
				        WHERE n.nspname = $1 AND p.prokind::text = ANY ($2::text[])) w
				      WHERE `+nameKey("w.name")+` > $3
				      ORDER BY key
				      LIMIT `+pageCut+`) x) y) z
				WHERE coalesce(z.before, -1) < $4
				ORDER BY z.key`, parent[1], procs, afterKey(after), procPage)
		case len(wanted) > 0:
			rows, err = pool.Query(ctx, `
				SELECT c.relname::text, c.relkind::text, coalesce(left(obj_description(c.oid, 'pg_class'), `+listCut+`), ''), 0::bigint
				FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = $1 AND c.relkind::text = ANY ($2::text[]) AND NOT c.relispartition
				  AND `+nameKey("c.relname")+` > $3
				ORDER BY `+nameKey("c.relname")+`
				LIMIT `+pageCut, parent[1], wanted, afterKey(after))
		default:
			return out, nil
		}
	}
	if err != nil {
		return out, s.wrap(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			name, relkind, comment string
			start                  int64
		)
		if err := rows.Scan(&name, &relkind, &comment, &start); err != nil {
			return out, s.wrap(ctx, err)
		}
		if len(out.Objects) == engine.ListPage || start >= int64(procPage) {
			out.More = true
			break
		}
		o := engine.Object{Ref: engine.Ref{Path: append(engine.Path(nil), parent...), Kind: kind, Name: name}, Container: len(parent) < 2}
		if len(parent) == 2 {
			o.Ref.Kind = kindOf(relkind)
		}
		o.Comment, o.CommentCut = cutText(comment, engine.ListComment)
		out.Objects = append(out.Objects, o)
	}
	rows.Close()
	return out, s.wrap(ctx, rows.Err())
}

// kindOf reads pg_class.relkind, and the letters F (function) and P
// (procedure) that the listing of routines writes.
func kindOf(relkind string) engine.Kind {
	switch relkind {
	case "v":
		return engine.KindView
	case "m":
		return KindMaterializedView
	case "S":
		return engine.KindSequence
	case "F":
		return engine.KindFunction
	case "P":
		return engine.KindProcedure
	default:
		return engine.KindTable
	}
}

// relation is a described relation with what the driver needs to read it.
type relation struct {
	engine.Relation
	oid uint32
	// types holds, by column name, what the grid's SQL needs to know of the
	// column's type (columnType).
	types map[string]columnType
}

// columnType is what the grid's SQL needs to know of a column's type: the
// type, and the type a domain is built on (the type itself otherwise), each
// with its kind (pg_type.typtype) and whether it is one of the server's own;
// and what the server offers for that base type: the comparison operators of
// pg_catalog it resolves (ops) and whether it sorts by it (sortable). See
// comparable and sortableType.
type columnType struct {
	oid, base      uint32
	kind, baseKind string
	baseName       string
	own, baseOwn   bool
	ops            []string
	sortable       bool
}

// firstNormalObjectId is the first OID the server gives to an object made
// after initdb ("System Catalog Initial Data", "OID Assignment": OIDs below
// it are assigned to the objects initdb makes, those of normal operation are
// 16384 or higher). A type below it is one of the server's own: no database
// user made it, and nobody who is not a superuser can change it.
const firstNormalObjectId = 16384

// trueArray is true where the type named by alias is an array in the sense the
// server's polymorphic anyarray matches: an element type and the array
// subscript handler (IsTrueArrayType, src/include/catalog/pg_type.h; "pg_type":
// typelem, typsubscript). A fixed-length type with an element (point, name) is
// not one.
func trueArray(alias string) string {
	return "(" + alias + ".typelem <> 0 AND " + alias + ".typsubscript = 'array_subscript_handler'::regproc)"
}

// defaultClass is true where the type named by alias has a default operator
// class of one of the index methods (btree 403, hash 405; "pg_am"), as the
// server finds one for a type (GetDefaultOpClass,
// src/backend/commands/indexcmds.c): for the type itself, for a type it is
// converted to without a function and without asking (pg_cast: castmethod b,
// castcontext i, "pg_cast"), or the polymorphic class of a range, multirange
// or enum ("Polymorphic Types"). The server sorts by a type's default btree
// class ("ORDER BY": "the default B-tree operator class for the expression's
// data type"), and compares the elements of an array by it, or for equality
// by the hash class's (array_eq and array_cmp, src/backend/utils/adt/
// arrayfuncs.c, take them from the type cache).
func defaultClass(alias, methods string) string {
	return `EXISTS (SELECT FROM pg_opclass k WHERE k.opcmethod IN (` + methods + `) AND k.opcdefault AND (
	           k.opcintype = ` + alias + `.oid
	        OR k.opcintype IN (SELECT c.casttarget FROM pg_cast c
	                           WHERE c.castsource = ` + alias + `.oid AND c.castmethod = 'b' AND c.castcontext = 'i')
	        OR (k.opcintype = 'anyrange'::regtype AND ` + alias + `.typtype = 'r')
	        OR (k.opcintype = 'anymultirange'::regtype AND ` + alias + `.typtype = 'm')
	        OR (k.opcintype = 'anyenum'::regtype AND ` + alias + `.typtype = 'e')))`
}

// binaryOp is true where pg_catalog has the binary operator op taking the type
// expression typ on both sides.
func binaryOp(op, typ string) string {
	return `EXISTS (SELECT FROM pg_operator o WHERE o.oprnamespace = 'pg_catalog'::regnamespace AND o.oprkind = 'b'
	        AND o.oprname = ` + op + ` AND o.oprleft = ` + typ + ` AND o.oprright = ` + typ + `)`
}

// comparable lists the comparison operators of pg_catalog (=, <>, <, <=, >,
// >=) the server resolves for a column of the type b compared with a
// parameter, as the driver writes it ("col OPERATOR(pg_catalog.op) $1",
// compared): the parameter is of no type, and is taken as the column's type
// ("Operator Type Resolution", step 2.a), so an operator taking b on both
// sides is the one found; failing that, the server's polymorphic one for an
// array (anyarray, whose comparison then needs one of the element type: el,
// defaultClass), a range (anyrange) and a multirange (anymultirange); failing
// those, the operator of the one type b is converted to without asking
// (pg_cast, castcontext i), where there is exactly one such type with the
// operator, or among several exactly one that is the preferred type of b's
// category (step 3.d: "keep those that accept preferred types ... at the most
// positions where type conversion will be required"; pg_type.typispreferred,
// typcategory), as text is for varchar; where the choice is less plain the
// server may find it ambiguous, and the driver does not offer the operator. A type of the
// server's own has no conversion made by a database user to another of the
// server's own types ("CREATE CAST": the maker must own one of the types).
//
// TestTheOperatorsOfEveryServerType holds this to what the server does for
// every type of the lab's server that a column can have, and for an array of
// each.
var comparable = `ARRAY(SELECT op FROM unnest(ARRAY['=', '<>', '<', '<=', '>', '>=']) op WHERE
	   ` + binaryOp("op", "b.oid") + `
	OR (` + trueArray("b") + ` AND ` + binaryOp("op", "'anyarray'::regtype") + ` AND
	    CASE WHEN op IN ('=', '<>') THEN ` + defaultClass("el", "403, 405") + ` ELSE ` + defaultClass("el", "403") + ` END)
	OR (b.typtype = 'r' AND ` + binaryOp("op", "'anyrange'::regtype") + `)
	OR (b.typtype = 'm' AND ` + binaryOp("op", "'anymultirange'::regtype") + `)
	OR (NOT ` + trueArray("b") + ` AND b.typtype NOT IN ('r', 'm') AND (
	       (SELECT count(*) FROM pg_cast c WHERE c.castsource = b.oid AND c.castcontext = 'i'
	        AND ` + binaryOp("op", "c.casttarget") + `) = 1
	    OR (SELECT count(*) FROM pg_cast c JOIN pg_type p ON p.oid = c.casttarget
	        WHERE c.castsource = b.oid AND c.castcontext = 'i' AND p.typispreferred AND p.typcategory = b.typcategory
	        AND ` + binaryOp("op", "c.casttarget") + `) = 1)))`

// sortableType is true where the server sorts by a column of the type b: b has
// a default btree class (defaultClass), and where b is an array, its element
// type has one too (the type cache gives an array the class array_ops only
// when its element has a comparison: array_element_has_compare,
// src/backend/utils/cache/typcache.c).
var sortableType = `(` + defaultClass("b", "403") + ` AND (NOT ` + trueArray("b") + ` OR ` + defaultClass("el", "403") + `))`

// The relation's own comment keeps the bound of every other text (maxText,
// with its mark); a column's type, default and comment are bounded by
// engine.ColumnText and flagged, its labels by engine.MaxChoices. The number
// of columns is bounded by the engine: 1600 per table ("Appendix K.
// PostgreSQL Limits": columns per table, 1600; and fewer where the row does
// not fit in a page). A label is a name, at most 63 bytes ("Enumerated
// Types": "An enum value's textual label is limited by the NAMEDATALEN
// setting compiled into PostgreSQL; in standard builds this means at most 63
// bytes"), and is never cut.

// Describe describes the relation, whether and how its rows can be changed
// (editIn), and its caution for the session's user (cautionIn), from the same
// transaction.
func (s *session) Describe(ctx context.Context, ref engine.Ref) (engine.Relation, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(ref); err != nil {
		return engine.Relation{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var rel relation
	if len(ref.Path) != 2 {
		return rel.Relation, notFound("%s is not inside a schema", ref.Name)
	}
	err := s.inRead(ctx, ref.Path[0], func(tx pgx.Tx) error {
		var err error
		if rel, err = s.describeIn(ctx, tx, ref); err != nil {
			return err
		}
		if err = s.editIn(ctx, tx, &rel); err != nil {
			return err
		}
		rel.Caution, err = s.cautionIn(ctx, tx, rel)
		return err
	})
	return rel.Relation, err
}

// maxRelationChoices bounds the labels of every enum column of one relation
// together, on the server, besides engine.MaxChoices for each column: a table
// of 1,600 columns of an enum of 1,000 labels of 63 bytes each would otherwise
// describe in about 100 MB. A column whose labels the bound leaves out, all or
// some, is flagged (Column.ChoicesCut) as one past MaxChoices is. It is a
// variable so that a lab test can lower it.
var maxRelationChoices = 20000

// maxColumnKeys is engine.MaxColumnKeys; a lab test lowers it.
var maxColumnKeys = engine.MaxColumnKeys

func (s *session) describeIn(ctx context.Context, tx pgx.Tx, ref engine.Ref) (relation, error) {
	var rel relation
	var relkind string
	err := tx.QueryRow(ctx, `
		SELECT c.oid, c.relkind::text, coalesce(left(obj_description(c.oid, 'pg_class'), `+textCut+`), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'f', 'v', 'm')`,
		ref.Path[1], ref.Name).Scan(&rel.oid, &relkind, &rel.Comment)
	if err == pgx.ErrNoRows {
		return rel, notFound("there is no table or view %s", ref.Name)
	}
	if err != nil {
		return rel, err
	}
	rel.Comment = bound(rel.Comment)
	rel.Ref = engine.Ref{Path: append(engine.Path(nil), ref.Path...), Kind: kindOf(relkind), Name: ref.Name}

	// Catalogs pg_attribute, pg_type, pg_attrdef, pg_enum, pg_collation,
	// pg_depend and pg_extension. A domain is classed by the type it is
	// built on. attidentity is a (always) or d (by default), attgenerated s
	// (stored) or, from version 18, v (virtual) ("pg_attribute"); the
	// expression of a generated column is its pg_attrdef entry, as a
	// default's is. attcollation is 0 for a type without collation
	// ("pg_attribute": "The defined collation of the column, or zero if the
	// column is not of a collatable data type").
	//
	// citext is classed as text only where the type is the one the citext
	// extension made: a type is a member of an extension where pg_depend
	// holds a dependency of type e on it ("pg_depend": DEPENDENCY_EXTENSION;
	// "Packaging Related Objects into an Extension"). Anybody who may create
	// a type in a schema may name it citext; the eighth review asked that
	// such a type not be taken for text. TestOnlyTheExtensionsCitextIsText.
	rows, err := tx.Query(ctx, `
		SELECT a.attnum, a.attname::text,
		       left(format_type(a.atttypid, a.atttypmod), `+columnCut+`),
		       NOT a.attnotnull,
		       left(pg_get_expr(d.adbin, d.adrelid), `+columnCut+`),
		       a.attgenerated::text, a.attidentity::text, coalesce(co.collname::text, ''),
		       coalesce(left(col_description(a.attrelid, a.attnum), `+columnCut+`), ''),
		       CASE WHEN b.oid < 16384 OR (b.typname = 'citext' AND EXISTS (
		           SELECT FROM pg_depend dep JOIN pg_extension x ON x.oid = dep.refobjid
		           WHERE dep.classid = 'pg_type'::regclass AND dep.objid = b.oid AND dep.objsubid = 0
		             AND dep.refclassid = 'pg_extension'::regclass AND dep.deptype = 'e' AND x.extname = 'citext'))
		       THEN b.typname::text ELSE '' END,
		       b.typtype::text, b.typcategory::text,
		       CASE WHEN b.typtype = 'e' THEN (SELECT count(*) FROM pg_enum e WHERE e.enumtypid = b.oid) ELSE 0 END,
		       t.oid, t.typtype::text, b.oid, format_type(b.oid, -1),
		       `+comparable+`,
		       `+sortableType+`
		FROM pg_attribute a
		JOIN pg_type t ON t.oid = a.atttypid
		JOIN pg_type b ON b.oid = CASE WHEN t.typtype = 'd' THEN t.typbasetype ELSE t.oid END
		LEFT JOIN pg_type el ON el.oid = b.typelem
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		LEFT JOIN pg_collation co ON co.oid = a.attcollation
		WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, rel.oid)
	if err != nil {
		return rel, err
	}
	defer rows.Close()
	at := make(map[int16]int)
	labelsOf := make(map[int16]int64)
	for rows.Next() {
		var (
			col                        engine.Column
			num                        int16
			expr                       *string
			generated, identity        string
			typname, typtype, category string
			labels                     int64
			ct                         columnType
		)
		if err := rows.Scan(&num, &col.Name, &col.Type, &col.Nullable, &expr, &generated, &identity, &col.Collation, &col.Comment,
			&typname, &typtype, &category, &labels, &ct.oid, &ct.kind, &ct.base, &ct.baseName,
			&ct.ops, &ct.sortable); err != nil {
			return rel, err
		}
		col.Generated = generated != ""
		col.Stored = generated == "s"
		switch {
		case col.Generated && expr != nil:
			e, cut := cutText(*expr, engine.ColumnText)
			col.Expression, col.ExpressionCut = &e, cut
		case expr != nil:
			d, cut := cutText(*expr, engine.ColumnText)
			col.Default, col.DefaultCut = &d, cut
		}
		switch identity {
		case "a":
			col.Identity = engine.IdentityAlways
		case "d":
			col.Identity = engine.IdentityByDefault
		}
		col.Type, col.TypeCut = cutText(col.Type, engine.ColumnText)
		col.Comment, col.CommentCut = cutText(col.Comment, engine.ColumnText)
		col.Class = classOf(typname, typtype, category)
		col.Keys = []engine.ColumnKey{}
		if labels > 0 {
			labelsOf[num] = labels
			col.Choices = []string{}
		}
		ct.baseKind = typtype
		ct.own, ct.baseOwn = ct.oid < firstNormalObjectId, ct.base < firstNormalObjectId
		if rel.types == nil {
			rel.types = make(map[string]columnType)
		}
		rel.types[col.Name] = ct
		at[num] = len(rel.Columns)
		rel.Columns = append(rel.Columns, col)
	}
	if err := rows.Err(); err != nil {
		return rel, err
	}
	rows.Close()

	if len(labelsOf) > 0 {
		// The labels of the enum columns, in the type's order, at most
		// MaxChoices and one more for each column, and at most
		// maxRelationChoices and one more in all.
		rows, err := tx.Query(ctx, `
			SELECT a.attnum, l.label
			FROM pg_attribute a
			JOIN pg_type t ON t.oid = a.atttypid
			JOIN pg_type b ON b.oid = CASE WHEN t.typtype = 'd' THEN t.typbasetype ELSE t.oid END
			CROSS JOIN LATERAL (SELECT e.enumlabel::text AS label, e.enumsortorder FROM pg_enum e
			                    WHERE e.enumtypid = b.oid ORDER BY e.enumsortorder LIMIT `+choicesCut+`) l
			WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped AND b.typtype = 'e'
			ORDER BY a.attnum, l.enumsortorder
			LIMIT $2`, rel.oid, maxRelationChoices+1)
		if err != nil {
			return rel, err
		}
		defer rows.Close()
		taken := 0
		for rows.Next() {
			var (
				num   int16
				label string
			)
			if err := rows.Scan(&num, &label); err != nil {
				return rel, err
			}
			i, ok := at[num]
			if !ok || taken == maxRelationChoices || len(rel.Columns[i].Choices) == engine.MaxChoices {
				continue
			}
			taken++
			rel.Columns[i].Choices = append(rel.Columns[i].Choices, label)
		}
		if err := rows.Err(); err != nil {
			return rel, err
		}
		rows.Close()
		for num, n := range labelsOf {
			c := &rel.Columns[at[num]]
			c.ChoicesCut = int64(len(c.Choices)) < n
		}
	}

	// The keys each column takes part in: the primary, unique and foreign
	// key constraints whose columns (conkey) hold it, at most maxColumnKeys
	// and one more for each column, and for a foreign key the column of the
	// table it points at in the same place (confkey) ("pg_constraint").
	rows, err = tx.Query(ctx, `
		SELECT a.attnum, k.contype::text, k.conname::text, tn.nspname::text, tc.relname::text, ta.attname::text
		FROM pg_attribute a
		CROSS JOIN LATERAL (
		    SELECT c.contype, c.conname, c.confrelid, c.confkey[array_position(c.conkey, a.attnum)] AS fk,
		           CASE c.contype WHEN 'p' THEN 0 WHEN 'u' THEN 1 ELSE 2 END AS rank, `+nameKey("c.conname")+` AS key
		    FROM pg_constraint c
		    WHERE c.conrelid = a.attrelid AND c.contype IN ('p', 'u', 'f') AND a.attnum = ANY (c.conkey)
		    ORDER BY rank, key
		    LIMIT $2) k
		LEFT JOIN pg_class tc ON tc.oid = k.confrelid
		LEFT JOIN pg_namespace tn ON tn.oid = tc.relnamespace
		LEFT JOIN pg_attribute ta ON ta.attrelid = k.confrelid AND ta.attnum = k.fk
		WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum, k.rank, k.key`, rel.oid, maxColumnKeys+1)
	if err != nil {
		return rel, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			num                 int16
			kind, name          string
			schema, table, attr *string
		)
		if err := rows.Scan(&num, &kind, &name, &schema, &table, &attr); err != nil {
			return rel, err
		}
		i, ok := at[num]
		if !ok {
			continue
		}
		c := &rel.Columns[i]
		if len(c.Keys) == maxColumnKeys {
			c.KeysCut = true
			continue
		}
		k := engine.ColumnKey{Kind: engine.KeyUnique, Constraint: name}
		switch kind {
		case "p":
			k.Kind = engine.KeyPrimary
		case "f":
			k.Kind = engine.KeyForeign
			if schema != nil && table != nil {
				k.Target = &engine.Ref{Path: engine.Path{ref.Path[0], *schema}, Kind: engine.KindTable, Name: *table}
			}
			if attr != nil {
				k.TargetColumn = *attr
			}
		}
		c.Keys = append(c.Keys, k)
	}
	if err := rows.Err(); err != nil {
		return rel, err
	}
	rows.Close()

	for i := range rel.Columns {
		rel.Columns[i].Filters = filtersOf(rel, rel.Columns[i].Name)
		_, err := ordered(rel, rel.Columns[i].Name)
		rel.Columns[i].Sortable = err == nil
	}

	// The key: the primary key, or else the smallest unique index that is
	// complete (no condition, no expression), checked at once, and has no
	// column that may be NULL. Catalog pg_index.
	err = tx.QueryRow(ctx, `
		SELECT ARRAY(
		    SELECT a.attname::text
		    FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
		    JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		    WHERE k.ord <= i.indnkeyatts
		    ORDER BY k.ord)
		FROM pg_index i
		WHERE i.indrelid = $1 AND i.indisunique AND i.indisvalid AND i.indimmediate
		  AND i.indpred IS NULL AND i.indexprs IS NULL
		  AND (i.indisprimary OR NOT EXISTS (
		        SELECT FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
		        JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		        WHERE k.ord <= i.indnkeyatts AND NOT a.attnotnull))
		ORDER BY i.indisprimary DESC, i.indnkeyatts, i.indexrelid
		LIMIT 1`, rel.oid).Scan(&rel.Key)
	if err != nil && err != pgx.ErrNoRows {
		return rel, err
	}
	return rel, nil
}

// classOf picks the grid's cell for a type, by the type's name in pg_type, its
// typtype and its typcategory ("pg_type", system catalogs).
func classOf(typname, typtype, category string) engine.TypeClass {
	if typtype == "e" {
		return engine.ClassEnum
	}
	if category == "A" || strings.HasPrefix(typname, "_") {
		return engine.ClassArray
	}
	switch typname {
	case "int2", "int4", "int8", "oid":
		return engine.ClassInteger
	case "numeric":
		return engine.ClassDecimal
	case "float4", "float8":
		return engine.ClassFloat
	case "bool":
		return engine.ClassBoolean
	case "date":
		return engine.ClassDate
	case "time", "timetz":
		return engine.ClassTime
	case "timestamp":
		return engine.ClassDateTime
	case "timestamptz":
		return engine.ClassDateTimeZone
	case "interval":
		return engine.ClassInterval
	case "bytea":
		return engine.ClassBinary
	case "json", "jsonb":
		return engine.ClassJSON
	case "uuid":
		return engine.ClassUUID
	case "text", "varchar", "bpchar", "name", "char", "citext":
		return engine.ClassText
	}
	return engine.ClassOther
}

// An Activity.ID names one statement, never only its connection: the third
// review's M1 listed a statement, let it end, and the stop of its ID then
// ended the statement the same connection had started since.
//
// The ID is the server process's number, the time the process started and the
// time the statement started, "<pid>-<backend_start>-<query_start>", the two
// times in microseconds since 1970, written in base 36 (pg_stat_activity, "The
// Cumulative Statistics System"). A number may come back for a new process,
// and the times tell the processes and their statements apart. Stop cancels
// in one statement, and only where all three still match a running statement
// (state active): one that has ended is not found, and nothing is cancelled.
// What is left is the time between the server reading pg_stat_activity and
// pg_cancel_backend sending its signal inside that one statement: a
// statement that ends and is followed by the next one of the same connection
// within that time (microseconds) can still be cancelled in its place.
//
// The bounds of the texts are stated at maxText.

// activityID writes an Activity.ID.
func activityID(pid int32, backend, query int64) string {
	return strconv.FormatInt(int64(pid), 10) + "-" + strconv.FormatInt(backend, 36) + "-" + strconv.FormatInt(query, 36)
}

// parseActivityID reads an Activity.ID strictly: three numbers as activityID
// writes them, nothing else.
func parseActivityID(id string) (pid int32, backend, query int64, ok bool) {
	if len(id) > 40 {
		return 0, 0, 0, false
	}
	parts := strings.Split(id, "-")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	p, err1 := strconv.ParseInt(parts[0], 10, 32)
	b, err2 := strconv.ParseInt(parts[1], 36, 64)
	q, err3 := strconv.ParseInt(parts[2], 36, 64)
	if err1 != nil || err2 != nil || err3 != nil || p <= 0 || activityID(int32(p), b, q) != id {
		return 0, 0, 0, false
	}
	return int32(p), b, q, true
}

// Activity asks for maxActivity statements and one more, the longest running
// first, each text cut on the server to one character over
// engine.ActivityText (activityCut). The server itself keeps only the first
// track_activity_query_size bytes of a statement's text, 1024 unless the
// server is set otherwise ("Run-time Statistics": track_activity_query_size;
// it can be changed only at server start), so a cut of the driver's shows
// only on a server set to keep more than engine.ActivityText.
func (s *session) Activity(ctx context.Context) (engine.Running, error) {
	ctx, done := s.bind(ctx)
	defer done()
	var out engine.Running
	pool, err := s.conns(ctx, s.settings.database)
	if err != nil {
		return out, err
	}
	// View pg_stat_activity, "The Cumulative Statistics System". A user who
	// may not see another user's statement gets a fixed text in its place.
	// The view shows every user the names of all databases and users with a
	// running statement; a sign-in bound to a list of databases is shown the
	// statements in its listed databases only (listedOnly). The session's
	// own consoles are seen before the list is asked and after it is read
	// (activity.go).
	before := s.ownRuns()
	rows, err := pool.Query(ctx, `
		SELECT a.pid, (extract(epoch FROM a.backend_start) * 1000000)::bigint,
		       (extract(epoch FROM a.query_start) * 1000000)::bigint,
		       coalesce(a.usename::text, ''), coalesce(a.datname::text, ''),
		       coalesce(left(a.query, `+activityCut+`), ''), a.query_start,
		       a.application_name = $1 AND a.usename = current_user
		FROM pg_stat_activity a
		WHERE a.state = 'active' AND a.pid <> pg_backend_pid() AND a.backend_type = 'client backend'
		  AND a.backend_start IS NOT NULL AND a.query_start IS NOT NULL
		  AND `+listedOnly("a.datname", "$3")+`
		ORDER BY a.query_start, a.pid
		LIMIT $2`, s.application, maxActivity+1, s.settings.listed.Names())
	if err != nil {
		return out, s.wrap(ctx, err)
	}
	defer rows.Close()
	type listed struct {
		a              engine.Activity
		pid            int32
		backend, query int64
	}
	var got []listed
	for rows.Next() {
		var l listed
		if err := rows.Scan(&l.pid, &l.backend, &l.query, &l.a.User, &l.a.Container, &l.a.Statement, &l.a.Since, &l.a.Own); err != nil {
			return out, s.wrap(ctx, err)
		}
		if len(got) == maxActivity {
			out.More = true
			break
		}
		got = append(got, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, s.wrap(ctx, err)
	}
	after := s.ownRuns()
	for _, l := range got {
		a := l.a
		stamp := stampOf(before, after, l.pid, l.query, l.a.Statement)
		a.ID = activityID(l.pid, l.backend, stamp)
		if stamp != l.query {
			// The same statement keeps its Since (engine.Activity).
			a.Since = time.UnixMicro(stamp).In(a.Since.Location())
		}
		if a.Statement == "<insufficient privilege>" {
			a.Statement = ""
		}
		a.User, a.Container = bound(a.User), bound(a.Container)
		a.Statement, a.StatementCut = cutText(a.Statement, engine.ActivityText)
		out.Entries = append(out.Entries, a)
	}
	return out, nil
}

func (s *session) Stop(ctx context.Context, id string) error {
	ctx, done := s.bind(ctx)
	defer done()
	pid, backend, query, ok := parseActivityID(id)
	if !ok {
		return notFound("there is no running statement %s", bound(id))
	}
	pool, err := s.pool(ctx, s.settings.database)
	if err != nil {
		return err
	}
	// The connection is taken before a console's stamp is held, so that the
	// console's statement is never kept from ending by a wait for one.
	conn, err := s.acquire(ctx, pool)
	if err != nil {
		return s.wrap(ctx, err)
	}
	defer conn.Release()
	// pg_cancel_backend, "Server Signaling Functions": it stops the
	// statement and leaves the connection and its transaction to their owner.
	// A statement of the session's own console that the ID names (its stamp,
	// activity.go) is cancelled while the console runs it, whatever its start
	// says now; any other only where all three still match. A sign-in bound
	// to a list of databases stops only what Activity shows it: a statement
	// in a database outside the list is not found (listedOnly).
	text := `
		SELECT pg_cancel_backend(a.pid)
		FROM pg_stat_activity a
		WHERE a.pid = $1 AND a.state = 'active'
		  AND (extract(epoch FROM a.backend_start) * 1000000)::bigint = $2
		  AND (extract(epoch FROM a.query_start) * 1000000)::bigint = $3
		  AND ` + listedOnly("a.datname", "$4")
	if c := s.ownConsole(pid); c != nil {
		c.stampMu.Lock()
		defer c.stampMu.Unlock()
		if c.running && c.stamped && c.stamp == query {
			text = `
		SELECT pg_cancel_backend(a.pid)
		FROM pg_stat_activity a
		WHERE a.pid = $1 AND a.state = 'active'
		  AND (extract(epoch FROM a.backend_start) * 1000000)::bigint = $2 AND $3::bigint IS NOT NULL
		  AND ` + listedOnly("a.datname", "$4")
		}
	}
	var sent bool
	err = conn.QueryRow(ctx, text, pid, backend, query, s.settings.listed.Names()).Scan(&sent)
	if err == pgx.ErrNoRows {
		return notFound("there is no running statement %s", id)
	}
	if err != nil {
		return s.wrap(ctx, err)
	}
	if !sent {
		return notFound("there is no running statement %s", id)
	}
	return nil
}

// Close ends life first, so that every call that runs ends at once, with its
// work on the server stopped as its context's end stops it, and then closes the
// consoles and the pools. A pool that is being made when Close runs is closed
// by its maker (pool).
func (s *session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.end()
	consoles := make([]*console, 0, len(s.consoles))
	for c := range s.consoles {
		consoles = append(consoles, c)
	}
	pools := s.pools
	s.pools = nil
	s.mu.Unlock()

	for _, c := range consoles {
		_ = c.Close()
	}
	for _, e := range pools {
		select {
		case <-e.ready:
			if e.pool != nil {
				e.pool.Close()
			}
		default:
		}
	}
	return nil
}

// afterKey is the bytes of a listing's after for its parameter: never nil, which
// the library would send as NULL, after which no name comes.
func afterKey(after string) []byte { return append(make([]byte, 0, len(after)), after...) }
