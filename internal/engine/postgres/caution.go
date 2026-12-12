package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The caution for a privileged reader (engine.Caution).
//
// A superuser who reads a relation runs, with a superuser's rights, every
// function the read calls that is not SECURITY DEFINER: a view's expressions
// and conditions, run with the rights of the user who reads ("CREATE VIEW":
// "functions called in the view are treated the same as if they had been
// called directly from the query using the view"), a child table's read, an
// index expression or a generated column's the planner may evaluate, a
// domain's CHECK where a value is cast to the domain, an aggregate's
// transition and final functions, a range type's subtype_diff the planner
// estimates with. The owner of such a function, or of a relation the read
// reaches, may be an account that is not a superuser, and so run their code
// with rights they do not have (the canary of the structure design, §6 of its
// proven SQL, ran it so on the lab's 17.12; TestTheCautionForASuperuser runs
// each way above). The caution names those owners. An account that is not a
// superuser never gets one: what it runs it could run itself.
//
// What a read reaches (reach): the relation; through each view's rules
// (pg_rewrite and its pg_depend entries on pg_class), the relations the view
// reads; through pg_inherits, every child and partition, a read of a parent
// reading them too ("Inheritance", "Table Partitioning"); to a depth of
// cautionDepth and at most cautionRelations relations. Of each relation: the
// relation and its columns, its indexes (pg_index), constraints
// (pg_constraint), extended statistics (pg_statistic_ext), rules
// (pg_rewrite), defaults and generated columns (pg_attrdef) and policies
// (pg_policy). The types they name (pg_depend on pg_type) and the result and
// argument types, OUT ones included (prorettype, proallargtypes or
// proargtypes), of every function they name, of the functions of the
// operators they name and of those functions' aggregates (a superuser's
// function whose result is another account's domain runs that domain's CHECK
// on what it returns, run so on the lab's 17.12); and through each type the
// types inside it, to a depth of cautionDepth: a domain's base
// (typbasetype), an array's element (typelem), a composite's attributes
// (typrelid, pg_attribute), a range's subtype and a multirange's range
// (pg_range); each domain's constraints (pg_constraint.contypid) are attached
// objects too. The functions they call are the pg_depend entries of the
// attached objects on pg_proc, the functions of the operators they use
// (pg_depend on pg_operator, pg_operator.oprcode) ("pg_depend": an
// expression's dependencies are recorded on the functions, operators and
// types it names), the support functions of each aggregate among them
// (pg_aggregate) and the functions of each range type reached (pg_range:
// rngcanonical, rngsubdiff).
//
// Owners counted: the owner who is not a superuser of a relation, of a
// function, and of a domain or a composite type reached. What counts is who
// may change what the read runs, not how it runs at this instant: run on the
// lab's 17.12, while another session held ACCESS SHARE on a view (the lock a
// read takes, and guarded's), the owners of what the view uses, none of them
// a superuser, each did without waiting: made a SECURITY DEFINER function
// INVOKER (so the owner of one is counted too), replaced a function's body,
// set a function's search_path, replaced an aggregate with CREATE OR REPLACE
// AGGREGATE, added a CHECK calling their function to a domain, added an
// attribute of such a domain to a composite type, and set an operator's
// RESTRICT. Of those, the operator's estimators are not their code: a
// function that takes internal cannot be written in SQL or PL/pgSQL, and only
// a superuser may write one in C, make a base type, an operator family or
// class, or name a planner support function (each refused to an account that
// is not a superuser on the lab's 17.12). Enum and range types are not
// counted: their owner can change no code a read runs (enum values are no
// code; a range's functions are fixed at CREATE TYPE, and their owners are
// counted).
//
// pg_attrdef and pg_policy are not in the design's query (its proven SQL,
// §6); run on the lab's 17.12, a generated column and a default record their
// function under pg_attrdef and a policy under pg_policy, so they are looked
// at here. A policy does not run for a superuser (run so: a policy under
// FORCE ROW LEVEL SECURITY ran nothing on a superuser's read); it is counted
// all the same. Not looked at, the known limits: a function called from
// inside another function's body (a body in PL/pgSQL records no dependency;
// only a body in SQL written BEGIN ATOMIC does, and that is the called
// function's, not followed), which is the trust a superuser placed in their
// own function where the outer one is a superuser's, and is counted where it
// is another account's; the result and argument types of a function found only
// through a domain's constraint (the domain's owner, who may change that
// constraint, is counted); triggers, which a read does not fire; the input and
// output functions of a base type, which only a superuser may make.
//
// When the reach passes its bounds, or its query its time limit, the caution
// applies all the same (fail closed), with a reason that says so.
//
// A change of rows (change.go) runs more than a read, and its reach ($5 of
// reachQuery) follows more: the triggers of every relation it writes
// (pg_trigger, whose pg_depend entries name the trigger's function and the
// functions of its WHEN condition, "CREATE TRIGGER"), a trigger firing for a
// row changed in a partition or child as for one of the table itself
// ("Triggers on Partitioned Tables" in "CREATE TRIGGER": a row trigger of a
// partitioned table is cloned to its partitions, which are reached through
// pg_inherits); the defaults of the domains it reaches (pg_type, whose
// pg_depend entries name what a domain's DEFAULT calls, "CREATE DOMAIN"), and
// with them the input and output functions of each type, which a value
// written as text runs; the CHECK constraints, defaults, generated columns and
// index expressions a read's reach looks at already; and the tables a foreign
// key ties to it ("CREATE TABLE", REFERENCES: "ON DELETE CASCADE", "SET
// NULL", "SET DEFAULT"): a table whose foreign key points at it with an action
// that changes rows (confdeltype or confupdtype c, n or d, "pg_constraint") is
// written by the change and followed as the relation is; a table whose key
// only checks it (NO ACTION, RESTRICT), and a table it points at itself, are
// read by the server's check and followed as a read's reach would follow them
// (leaf), not through their triggers or their own foreign keys. The server
// runs a foreign key's check and action as the owner of the table it reads or
// writes (ri_triggers.c, src/backend/utils/adt, PostgreSQL 17:
// SetUserIdAndSecContext to the relation's owner), so their owners are in the
// caution with whatever that runs. A change's caution has its own reasons,
// so a read's token never acknowledges a change's, nor the other way round.

// The bounds of the reach; variables so that a lab test can lower them.
var (
	cautionDepth     = 8
	cautionRelations = 10000
	cautionTimeout   = engine.StructureTimeout
)

// The reasons of a caution, texts the driver ships: those of a read, and
// those of a change (change.go), which differ in their words and so in the
// token (caution).
const (
	reasonOwners    engine.Text = "postgresql.caution.owners"
	reasonBound     engine.Text = "postgresql.caution.bound"
	reasonTimeLimit engine.Text = "postgresql.caution.time_limit"

	reasonWriteOwners    engine.Text = "postgresql.caution.write_owners"
	reasonWriteBound     engine.Text = "postgresql.caution.write_bound"
	reasonWriteTimeLimit engine.Text = "postgresql.caution.write_time_limit"
)

// reasons are the reasons of a read's caution (false) and a change's (true).
var reasons = map[bool]struct{ owners, bound, timeLimit engine.Text }{
	false: {reasonOwners, reasonBound, reasonTimeLimit},
	true:  {reasonWriteOwners, reasonWriteBound, reasonWriteTimeLimit},
}

// reachQuery computes what a read of the relation $1 reaches, to a depth of
// $2 and at most $3 relations and one more, and answers: the number of
// relations found (at most $3 + 1), the deepest depth reached, the owners to
// name (at most $4 and one more, in the order of nameKey) and how many there
// are, and a digest of every object owned by one of them with its owner, in
// one order. The digest is what the token names, so that a new child, a new
// function or another owner in the reach makes a new token, even where the
// set of owners stays the same. sha256 is "Binary String Functions and
// Operators"; the text digested is digits and letters only, so it is the same
// in every encoding.
var reachQuery = `
WITH RECURSIVE reach(oid, depth, leaf) AS (
  SELECT $1::oid, 0, false
  UNION
  SELECT x.oid, r.depth + 1, x.leaf FROM reach r, LATERAL (
    SELECT d.refobjid AS oid, r.leaf FROM pg_rewrite w
      JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = w.oid AND d.refclassid = 'pg_class'::regclass
     WHERE w.ev_class = r.oid AND d.refobjid <> r.oid
    UNION ALL
    SELECT h.inhrelid, r.leaf FROM pg_inherits h WHERE h.inhparent = r.oid
    UNION ALL
    SELECT f.conrelid, NOT (f.confdeltype IN ('c', 'n', 'd') OR f.confupdtype IN ('c', 'n', 'd'))
      FROM pg_constraint f WHERE $5 AND NOT r.leaf AND f.contype = 'f' AND f.confrelid = r.oid
    UNION ALL
    SELECT f.confrelid, true FROM pg_constraint f WHERE $5 AND NOT r.leaf AND f.contype = 'f' AND f.conrelid = r.oid) x
  WHERE r.depth < $2
),
rels AS (SELECT oid, bool_and(leaf) AS leaf FROM reach GROUP BY oid LIMIT $3 + 1),
direct(classid, objid) AS (
  SELECT 'pg_class'::regclass, oid FROM rels
  UNION ALL SELECT 'pg_class'::regclass, i.indexrelid FROM pg_index i JOIN rels ON rels.oid = i.indrelid
  UNION ALL SELECT 'pg_constraint'::regclass, c.oid FROM pg_constraint c JOIN rels ON rels.oid = c.conrelid
  UNION ALL SELECT 'pg_statistic_ext'::regclass, s.oid FROM pg_statistic_ext s JOIN rels ON rels.oid = s.stxrelid
  UNION ALL SELECT 'pg_rewrite'::regclass, w.oid FROM pg_rewrite w JOIN rels ON rels.oid = w.ev_class
  UNION ALL SELECT 'pg_attrdef'::regclass, a.oid FROM pg_attrdef a JOIN rels ON rels.oid = a.adrelid
  UNION ALL SELECT 'pg_policy'::regclass, p.oid FROM pg_policy p JOIN rels ON rels.oid = p.polrelid
  UNION ALL SELECT 'pg_trigger'::regclass, g.oid FROM pg_trigger g JOIN rels ON rels.oid = g.tgrelid WHERE $5 AND NOT rels.leaf
),
named(oid) AS (
  SELECT d.refobjid FROM direct a
    JOIN pg_depend d ON d.classid = a.classid AND d.objid = a.objid AND d.refclassid = 'pg_proc'::regclass
  UNION
  SELECT o.oprcode FROM direct a
    JOIN pg_depend d ON d.classid = a.classid AND d.objid = a.objid AND d.refclassid = 'pg_operator'::regclass
    JOIN pg_operator o ON o.oid = d.refobjid
),
signed(oid) AS (
  SELECT oid FROM named
  UNION
  SELECT unnest(ARRAY[g.aggtransfn, g.aggfinalfn, g.aggcombinefn, g.aggserialfn, g.aggdeserialfn,
                      g.aggmtransfn, g.aggminvtransfn, g.aggmfinalfn]::oid[])
    FROM pg_aggregate g JOIN named ON named.oid = g.aggfnoid
),
types(oid, depth) AS (
  SELECT oid, 0 FROM (
    SELECT d.refobjid AS oid FROM direct a
      JOIN pg_depend d ON d.classid = a.classid AND d.objid = a.objid AND d.refclassid = 'pg_type'::regclass
    UNION
    SELECT p.prorettype FROM signed JOIN pg_proc p ON p.oid = signed.oid
    UNION
    SELECT unnest(coalesce(p.proallargtypes, p.proargtypes::oid[])) FROM signed JOIN pg_proc p ON p.oid = signed.oid) seeds
  UNION
  SELECT x.oid, t.depth + 1 FROM types t, LATERAL (
    SELECT y.typbasetype AS oid FROM pg_type y WHERE y.oid = t.oid AND y.typbasetype <> 0
    UNION ALL
    SELECT y.typelem FROM pg_type y WHERE y.oid = t.oid AND y.typelem <> 0
    UNION ALL
    SELECT f.atttypid FROM pg_type y JOIN pg_attribute f ON f.attrelid = y.typrelid
     WHERE y.oid = t.oid AND y.typrelid <> 0 AND f.attnum > 0 AND NOT f.attisdropped
    UNION ALL
    SELECT g.rngsubtype FROM pg_range g WHERE g.rngtypid = t.oid
    UNION ALL
    SELECT g.rngtypid FROM pg_range g WHERE g.rngmultitypid = t.oid) x
  WHERE t.depth < $2
),
attached(classid, objid) AS (
  SELECT classid, objid FROM direct
  UNION ALL SELECT 'pg_constraint'::regclass, c.oid FROM pg_constraint c JOIN (SELECT DISTINCT oid FROM types) t ON t.oid = c.contypid
  UNION ALL SELECT 'pg_type'::regclass, t.oid FROM (SELECT DISTINCT oid FROM types) t WHERE $5
),
called(oid) AS (
  SELECT d.refobjid FROM attached a
    JOIN pg_depend d ON d.classid = a.classid AND d.objid = a.objid AND d.refclassid = 'pg_proc'::regclass
  UNION
  SELECT o.oprcode FROM attached a
    JOIN pg_depend d ON d.classid = a.classid AND d.objid = a.objid AND d.refclassid = 'pg_operator'::regclass
    JOIN pg_operator o ON o.oid = d.refobjid
),
funcs(oid) AS (
  SELECT oid FROM called
  UNION
  SELECT unnest(ARRAY[g.aggtransfn, g.aggfinalfn, g.aggcombinefn, g.aggserialfn, g.aggdeserialfn,
                      g.aggmtransfn, g.aggminvtransfn, g.aggmfinalfn]::oid[])
    FROM pg_aggregate g JOIN called ON called.oid = g.aggfnoid
  UNION
  SELECT unnest(ARRAY[g.rngcanonical, g.rngsubdiff]::oid[])
    FROM pg_range g JOIN (SELECT DISTINCT oid FROM types) t ON t.oid = g.rngtypid
),
owned(kind, oid, owner) AS (
  SELECT 'r', c.oid, c.relowner FROM rels JOIN pg_class c ON c.oid = rels.oid
    JOIN pg_roles o ON o.oid = c.relowner WHERE NOT o.rolsuper
  UNION
  SELECT 'f', p.oid, p.proowner FROM funcs JOIN pg_proc p ON p.oid = funcs.oid
    JOIN pg_roles o ON o.oid = p.proowner WHERE NOT o.rolsuper
  UNION
  SELECT 't', y.oid, y.typowner FROM (SELECT DISTINCT oid FROM types) t JOIN pg_type y ON y.oid = t.oid
    JOIN pg_roles o ON o.oid = y.typowner WHERE NOT o.rolsuper AND y.typtype IN ('d', 'c')
),
owners AS (SELECT DISTINCT pg_get_userbyid(owner)::text AS name FROM owned)
SELECT (SELECT count(*) FROM rels),
       greatest((SELECT coalesce(max(depth), 0) FROM reach), (SELECT coalesce(max(depth), 0) FROM types)),
       ARRAY(SELECT name FROM owners ORDER BY ` + nameKey("name") + ` LIMIT $4 + 1),
       (SELECT count(*) FROM owners),
       (SELECT encode(sha256(convert_to(coalesce(string_agg(kind || oid::text || '.' || owner::text, ',' ORDER BY kind, oid), ''), 'UTF8')), 'hex')
          FROM owned)`

// superIn reports whether the session's user is a superuser ("pg_roles":
// rolsuper). It is asked for every read: the attribute may change while the
// session lasts.
func (s *session) superIn(ctx context.Context, tx pgx.Tx) (bool, error) {
	var super bool
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT rolsuper FROM pg_roles WHERE rolname = current_user), false)`).Scan(&super)
	return super, err
}

// cautionIn computes, in a structure read's transaction, the caution of a
// described relation for the session's user: nil for a user who is not a
// superuser, and for a relation whose reach every owner of is one.
func (s *session) cautionIn(ctx context.Context, tx pgx.Tx, rel relation) (*engine.Caution, error) {
	super, err := s.superIn(ctx, tx)
	if err != nil || !super {
		return nil, err
	}
	return s.reachIn(ctx, tx, rel, false)
}

// reachIn computes the caution of a relation for a superuser. The query runs
// under a savepoint with its own time limit: when the limit stops it, the
// transaction goes on from the savepoint, and the caution applies with the
// reason that says so. The transaction's own limit (readBegin) is set again
// afterwards: SET LOCAL inside a savepoint lasts past its release ("SET":
// "The effects of SET LOCAL last only till the end of the current
// transaction"; run on the lab's 17.12: a SET LOCAL after SAVEPOINT stays
// after RELEASE, and is undone by ROLLBACK TO SAVEPOINT).
//
// The query runs without JIT compilation, and the session's own setting is
// set again afterwards ("Just-in-Time Compilation (JIT)", "When to JIT?": a
// query whose estimated cost passes jit_above_cost is compiled). Run on the
// lab's 17.12: the
// query's estimate passes the default, and its compilation took about 125 ms
// where the query itself ran in about 1 ms.
func (s *session) reachIn(ctx context.Context, tx pgx.Tx, rel relation, write bool) (*engine.Caution, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	var (
		found, depth, many int64
		owners             []string
		digest             string
	)
	_, err = sp.Exec(ctx, "SET LOCAL statement_timeout = "+strconv.FormatInt(cautionTimeout.Milliseconds(), 10))
	if err == nil {
		_, err = sp.Exec(ctx, "SET LOCAL jit = off")
	}
	if err == nil {
		err = sp.QueryRow(ctx, reachQuery, rel.oid, cautionDepth, cautionRelations, engine.MaxCautionOwners, write).
			Scan(&found, &depth, &owners, &many, &digest)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" && ctx.Err() == nil {
		if rerr := sp.Rollback(ctx); rerr != nil {
			return nil, rerr
		}
		return s.caution(rel, reasons[write].timeLimit, nil, false, ""), nil
	}
	if err != nil {
		_ = sp.Rollback(ctx)
		return nil, err
	}
	if err := sp.Commit(ctx); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = "+strconv.FormatInt(engine.StructureTimeout.Milliseconds(), 10)); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SET LOCAL jit TO DEFAULT"); err != nil {
		return nil, err
	}
	cut := false
	if len(owners) > engine.MaxCautionOwners {
		owners, cut = owners[:engine.MaxCautionOwners], true
	}
	switch {
	case found > int64(cautionRelations) || depth >= int64(cautionDepth):
		return s.caution(rel, reasons[write].bound, owners, cut, digest), nil
	case many > 0:
		return s.caution(rel, reasons[write].owners, owners, cut, digest), nil
	}
	return nil, nil
}

// caution makes a caution. Its token is a digest of the relation (its
// database and oid), the reason and the digest of what the reach found
// (reachQuery).
func (s *session) caution(rel relation, reason engine.Text, owners []string, cut bool, digest string) *engine.Caution {
	sum := sha256.Sum256([]byte(rel.Ref.Path[0] + "\x00" + strconv.FormatUint(uint64(rel.oid), 10) + "\x00" + string(reason) + "\x00" + digest))
	if owners == nil {
		owners = []string{}
	}
	return &engine.Caution{Owners: owners, OwnersCut: cut, Reason: reason, Token: hex.EncodeToString(sum[:16])}
}

// errCaution refuses a read that a caution applies to.
func errCaution(c *engine.Caution) error {
	return &engine.Error{Code: engine.CodeCaution, Position: -1, Caution: c,
		Message: "reading these rows may run code of another account with a superuser's rights; it is read only once the caution is acknowledged"}
}

// guarded describes a relation for a Read or a Count, in tx, and holds the
// read to its caution. For a superuser the relation is locked first, ACCESS
// SHARE, the lock a read takes itself ("Explicit Locking", Table-Level
// Locks), within the transaction's lock_timeout; a lock on a view locks the
// relations it reads, and one on a table its children ("LOCK": "the view's
// defining query is also recursively locked"; "If ONLY is not specified, the
// table and all its descendant tables (if any) are locked"). Then the
// relation is described and its caution computed again, and the read is
// refused unless ack is the caution's token. LOCK TABLE runs no code of the
// relation's owner (the structure design's proven SQL, §6).
//
// What the lock holds off until the read ends is what takes ACCESS
// EXCLUSIVE: a change of the relation's owner, a new policy, a view replaced
// (run on the lab's 17.12: ALTER TABLE OWNER and CREATE POLICY waited behind
// it). It does not hold off what takes a weaker lock or none: CREATE INDEX,
// CREATE TABLE ... INHERITS, ALTER FUNCTION ... OWNER (run so too). Each of
// those needs the owner of the table or function, which is in the caution
// already, or a superuser; made before the token is compared, it changes the
// token. A materialized view and a foreign table are not locked: the server
// refuses LOCK TABLE on them ("cannot lock relation", run on the lab's
// 17.12), and the read's own lock comes with its SELECT.
func (s *session) guarded(ctx context.Context, tx pgx.Tx, ref engine.Ref, ack string) (relation, error) {
	if len(ref.Path) != 2 {
		return relation{}, notFound("%s is not inside a schema", ref.Name)
	}
	super, err := s.superIn(ctx, tx)
	if err != nil {
		return relation{}, err
	}
	if super {
		var relkind string
		err := tx.QueryRow(ctx, `SELECT c.relkind::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2`, ref.Path[1], ref.Name).Scan(&relkind)
		if err == pgx.ErrNoRows {
			return relation{}, notFound("there is no table or view %s", ref.Name)
		}
		if err != nil {
			return relation{}, err
		}
		if relkind == "r" || relkind == "p" || relkind == "v" {
			if _, err := tx.Exec(ctx, "LOCK TABLE "+qualified(ref)+" IN ACCESS SHARE MODE"); err != nil {
				return relation{}, err
			}
		}
	}
	rel, err := s.describeIn(ctx, tx, ref)
	if err != nil {
		return rel, err
	}
	if super {
		c, err := s.reachIn(ctx, tx, rel, false)
		if err != nil {
			return rel, err
		}
		if c != nil && c.Token != ack {
			return rel, errCaution(c)
		}
	}
	if guardedHook != nil {
		guardedHook()
	}
	return rel, nil
}

// guardedHook, when a test sets it, runs after a read's caution was held and
// before its rows are read.
var guardedHook func()
