package postgres

import (
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file says what a statement does, from its words.
//
// The rule, since the second independent review of 4 December 2026: a class
// that does not ask (read, write, structure, transaction, session) is given
// only to a form of statement written down here, from the documentation's
// reference "SQL Commands" (PostgreSQL 17), each form under the name of its
// page. Every other form, and every word this file does not know at a place
// where it decides, is EffectUnknown, which asks like a destructive statement.
// Twice a list of the dangerous forms under one first word (CREATE, INSERT)
// let a form through that nobody had listed; a list of the harmless forms can
// only fail by asking too often.
//
// A statement of a class that does not ask, which runs a query of its own at
// once (a query, CREATE TABLE ... AS, SELECT ... INTO, CREATE MATERIALIZED
// VIEW ... AS, EXPLAIN, INSERT ... SELECT, the source of a MERGE), is unknown
// when that query holds a word that opens a statement which changes data
// (changesData): "WITH Queries", section "Data-Modifying Statements in WITH",
// allows such a statement at the top of the query that CREATE TABLE ... AS
// runs (the second review's C1 deleted every row that way, checked on the
// lab's 17.12). A definition whose body runs later (a function, a procedure,
// a trigger, a rule, a view, a policy) is structure whatever its body says.
//
// The two tables of TestRecognisedForms and TestFormsThatAsk (classify_test.go)
// are the specification of this file.

// view is a statement's tokens, with the small questions the classes ask.
type view []token

// word returns the word at i, or "" where there is none.
func (v view) word(i int) string {
	if i >= 0 && i < len(v) && v[i].kind == tokWord {
		return v[i].word
	}
	return ""
}

// other reports whether the token at i is the character c.
func (v view) other(i int, c string) bool { return i >= 0 && i < len(v) && isOther(v[i], c) }

// name reports whether the token at i may be a name: a word or a quoted name.
func (v view) name(i int) bool {
	return i >= 0 && i < len(v) && (v[i].kind == tokWord || v[i].kind == tokQuoted)
}

// has reports whether the statement holds one of the words anywhere.
func (v view) has(words ...string) bool {
	for _, t := range v {
		if t.kind != tokWord {
			continue
		}
		for _, w := range words {
			if t.word == w {
				return true
			}
		}
	}
	return false
}

// top returns the position of the first word w at or after from, outside the
// parentheses opened from there on, or -1.
func (v view) top(from int, w string) int {
	depth := 0
	for i := max(from, 0); i < len(v); i++ {
		switch {
		case isOther(v[i], "("):
			depth++
		case isOther(v[i], ")"):
			if depth > 0 {
				depth--
			}
		case depth == 0 && isWord(v[i], w):
			return i
		}
	}
	return -1
}

// segments cuts the tokens from position from on at the commas outside
// parentheses: the list of actions of an ALTER statement.
func (v view) segments(from int) []view {
	var out []view
	depth, start := 0, from
	for i := from; i < len(v); i++ {
		switch {
		case isOther(v[i], "("):
			depth++
		case isOther(v[i], ")"):
			if depth > 0 {
				depth--
			}
		case depth == 0 && isOther(v[i], ","):
			out = append(out, v[start:i])
			start = i + 1
		}
	}
	return append(out, v[start:])
}

// relation passes over [IF EXISTS] [ONLY] name[.name ...] [*] from position i
// and returns the position after it, or -1.
func (v view) relation(i int) int {
	if v.word(i) == "IF" && v.word(i+1) == "EXISTS" {
		i += 2
	}
	if v.word(i) == "ONLY" {
		i++
	}
	if !v.name(i) {
		return -1
	}
	i++
	for v.other(i, ".") && v.name(i+1) {
		i += 2
	}
	if v.other(i, "*") {
		i++
	}
	return i
}

// changing are the words that open a statement which changes data or runs
// another statement: "INSERT", "UPDATE", "DELETE", "MERGE", "TRUNCATE",
// "DROP", "CALL", "EXECUTE", "DO".
var changing = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "TRUNCATE": true,
	"DROP": true, "CALL": true, "EXECUTE": true, "DO": true,
}

// changesData reports whether the tokens hold a word that opens a statement
// which changes data. Not counted: a word after a point, which is a name
// (t.delete); UPDATE in a locking clause, FOR UPDATE and FOR NO KEY UPDATE
// ("SELECT", "The Locking Clause"); and DO UPDATE, DO NOTHING of an INSERT's
// ON CONFLICT ("INSERT"), whose INSERT is the statement itself. A word used as
// a name without a point (SELECT 1 AS delete) is counted, and the statement
// asks: that is the side this file errs on.
func changesData(v view) bool {
	for i, t := range v {
		if t.kind != tokWord || !changing[t.word] || v.other(i-1, ".") {
			continue
		}
		switch t.word {
		case "UPDATE":
			if p := v.word(i - 1); p == "FOR" || p == "KEY" || p == "DO" {
				continue
			}
		case "DO":
			if n := v.word(i + 1); n == "UPDATE" || n == "NOTHING" {
				continue
			}
		}
		return true
	}
	return false
}

// words classes a statement by its words.
func words(tokens []token) engine.Effect {
	v := view(tokens)
	if v.other(0, "(") {
		// A statement that opens with a parenthesis is a query in
		// parentheses ("SELECT", select_with_parens in gram.y): (SELECT 1)
		// UNION (SELECT 2), ((SELECT 1)), (TABLE t) LIMIT 1. No other
		// statement opens so; (DELETE ...), (INSERT ...), (EXPLAIN ...) and
		// (CREATE ...) are syntax errors (checked on the lab's 17.12). A
		// data-modifying WITH inside runs, and a SELECT INTO inside makes a
		// table: (SELECT 1 INTO x) did; both ask.
		i := 0
		for v.other(i, "(") {
			i++
		}
		switch v.word(i) {
		case "SELECT", "VALUES", "TABLE", "WITH":
			if changesData(v) || v.has("INTO") {
				return engine.EffectUnknown
			}
			return engine.EffectRead
		}
		return engine.EffectUnknown
	}
	switch v.word(0) {
	case "SELECT", "VALUES", "TABLE", "WITH":
		// "SELECT", "VALUES", "TABLE" (a form of SELECT), and "WITH
		// Queries". SELECT ... INTO makes a table from the query ("SELECT
		// INTO").
		if changesData(v) {
			return engine.EffectUnknown
		}
		if v.top(0, "INTO") >= 0 {
			return engine.EffectStructure
		}
		return engine.EffectRead
	case "SHOW":
		// "SHOW": SHOW name, SHOW ALL.
		if v.name(1) {
			return engine.EffectRead
		}
	case "EXPLAIN":
		return explain(v)
	case "INSERT":
		// "INSERT". An upsert (ON CONFLICT DO UPDATE) changes the rows
		// whose keys match the rows the person gives: a write by the
		// contract (EffectWrite).
		if changesData(v[1:]) || systemRelations(v) {
			return engine.EffectUnknown
		}
		return engine.EffectWrite
	case "MERGE":
		if systemRelations(v) {
			return engine.EffectUnknown
		}
		return merge(v)
	case "UPDATE", "DELETE":
		// "UPDATE", "DELETE". A WITH in front makes the first word WITH.
		if changesData(v[1:]) || systemRelations(v) {
			return engine.EffectUnknown
		}
		if condition(tokens) {
			return engine.EffectWrite
		}
		return engine.EffectDestructive
	case "TRUNCATE", "DROP":
		return engine.EffectDestructive
	case "CREATE":
		return create(v)
	case "ALTER":
		return alter(v)
	case "COMMENT":
		return comment(v)
	case "GRANT", "REVOKE":
		return grant(v)
	case "REFRESH":
		// "REFRESH MATERIALIZED VIEW" runs the view's stored query again;
		// WITH NO DATA empties the view.
		if v.word(1) != "MATERIALIZED" || v.word(2) != "VIEW" {
			return engine.EffectUnknown
		}
		for i := range v {
			if v.word(i) == "WITH" && v.word(i+1) == "NO" && v.word(i+2) == "DATA" {
				return engine.EffectDestructive
			}
		}
		return engine.EffectStructure
	case "REINDEX", "CLUSTER", "VACUUM", "ANALYZE", "ANALYSE":
		// "REINDEX", "CLUSTER", "VACUUM", "ANALYZE": they rebuild, reorder
		// or measure what is there.
		return engine.EffectStructure
	case "BEGIN", "END", "ABORT", "SAVEPOINT", "RELEASE":
		// "BEGIN", "END", "ABORT", "SAVEPOINT", "RELEASE SAVEPOINT".
		return engine.EffectTransaction
	case "START":
		// "START TRANSACTION".
		if v.word(1) == "TRANSACTION" {
			return engine.EffectTransaction
		}
	case "COMMIT", "ROLLBACK":
		// "COMMIT", "ROLLBACK", "ROLLBACK TO SAVEPOINT". COMMIT PREPARED and
		// ROLLBACK PREPARED end a prepared transaction, possibly another
		// session's ("COMMIT PREPARED", "ROLLBACK PREPARED").
		if v.word(1) != "PREPARED" {
			return engine.EffectTransaction
		}
	case "SET", "RESET":
		// "SET", "SET CONSTRAINTS", "SET ROLE", "SET SESSION
		// AUTHORIZATION", "SET TRANSACTION", "RESET": each sets a value of
		// this session or of its transaction. A setting of the server is
		// ALTER SYSTEM, of a database or a role ALTER DATABASE and ALTER
		// ROLE, all unknown below. A setting of laterSettings asks, in SET,
		// SET SESSION, SET LOCAL and RESET alike.
		if v.name(1) && !laterSetting(v) {
			return engine.EffectSession
		}
	case "LISTEN", "UNLISTEN", "DEALLOCATE":
		// "LISTEN", "UNLISTEN", "DEALLOCATE".
		return engine.EffectSession
	case "DISCARD":
		// "DISCARD": ALL and TEMP drop the session's temporary tables.
		if w := v.word(1); w == "PLANS" || w == "SEQUENCES" {
			return engine.EffectSession
		}
	case "DECLARE":
		return declare(v)
	case "FETCH", "MOVE":
		// "FETCH", "MOVE": rows of a cursor of this session, and its
		// position. What the cursor's query does was classed when it was
		// declared (declare); a cursor opened by a function the person
		// wrote is classed with that function (the limit stated at acting).
		if motion(v) {
			return engine.EffectSession
		}
	case "CLOSE":
		// "CLOSE": a cursor of this session, or all of them.
		if len(v) == 2 && v.name(1) {
			return engine.EffectSession
		}
	}
	// PREPARE (and PREPARE TRANSACTION), EXECUTE, DO, CALL, COPY, LOCK,
	// NOTIFY, CHECKPOINT, LOAD, IMPORT FOREIGN SCHEMA, REASSIGN OWNED,
	// SECURITY LABEL, and everything else.
	return engine.EffectUnknown
}

// explainOptions are the options of "EXPLAIN" (PostgreSQL 17) that do not run
// the statement: VERBOSE, COSTS, SETTINGS, GENERIC_PLAN, BUFFERS, SUMMARY,
// MEMORY and FORMAT. ANALYZE runs it; SERIALIZE, WAL and TIMING are taken only
// with ANALYZE and are not listed either.
var explainOptions = map[string]bool{
	"VERBOSE": true, "COSTS": true, "SETTINGS": true, "GENERIC_PLAN": true, "BUFFERS": true,
	"SUMMARY": true, "MEMORY": true, "FORMAT": true,
}

// explainValues are the plain values an option of EXPLAIN may take: a Boolean
// ("TRUE, FALSE, ON, OFF", or a number) or a format.
var explainValues = map[string]bool{
	"TRUE": true, "FALSE": true, "ON": true, "OFF": true, "TEXT": true, "XML": true, "JSON": true, "YAML": true,
}

// explain classes "EXPLAIN", which plans a statement without running it unless
// ANALYZE is given. A read only where every option is a plain word of
// explainOptions, with at most a plain value (explainValues or a number), or
// the old form EXPLAIN [VERBOSE], and the statement a query that changes no
// data. Any other option list is unknown: the third review's L1 ran the
// statement through EXPLAIN ("analyze") SELECT 1 INTO t and EXPLAIN
// (U&"analyze", costs off) CREATE TABLE t AS SELECT 1, a quoted name being the
// option ANALYZE for the server.
func explain(v view) engine.Effect {
	if v.has("ANALYZE", "ANALYSE") {
		return engine.EffectUnknown
	}
	i := 1
	switch {
	case v.other(1, "("):
		i = 2
		for {
			if !explainOptions[v.word(i)] {
				return engine.EffectUnknown
			}
			i++
			if explainValues[v.word(i)] || v.other(i, "0") {
				i++
			}
			if v.other(i, ",") {
				i++
				continue
			}
			if !v.other(i, ")") {
				return engine.EffectUnknown
			}
			i++
			break
		}
	case v.word(1) == "VERBOSE":
		i = 2
	}
	switch v.word(i) {
	case "SELECT", "VALUES", "TABLE", "WITH":
	default:
		if !v.other(i, "(") {
			return engine.EffectUnknown
		}
	}
	if changesData(v[i:]) {
		return engine.EffectUnknown
	}
	return engine.EffectRead
}

// declare classes "DECLARE" name [BINARY] [ASENSITIVE | INSENSITIVE] [[NO]
// SCROLL] CURSOR [{WITH | WITHOUT} HOLD] FOR query: the cursor is the session's,
// and its query, which runs as rows are fetched, is classed by the rules of a
// query here, now. A query that only reads makes it a session statement (an
// acting function in it lowers that, calls); any other class asks. A SELECT
// INTO is refused by the server in a cursor and asks here.
func declare(v view) engine.Effect {
	if !v.name(1) {
		return engine.EffectUnknown
	}
	i := 2
	for {
		switch v.word(i) {
		case "BINARY", "ASENSITIVE", "INSENSITIVE", "SCROLL":
			i++
			continue
		case "NO":
			if v.word(i+1) == "SCROLL" {
				i += 2
				continue
			}
		}
		break
	}
	if v.word(i) != "CURSOR" {
		return engine.EffectUnknown
	}
	i++
	if w := v.word(i); (w == "WITH" || w == "WITHOUT") && v.word(i+1) == "HOLD" {
		i += 2
	}
	if v.word(i) != "FOR" || i+1 >= len(v) {
		return engine.EffectUnknown
	}
	if words(v[i+1:]) != engine.EffectRead {
		return engine.EffectUnknown
	}
	return engine.EffectSession
}

// motion reports whether a FETCH or MOVE reads as one ("FETCH": [direction]
// [FROM | IN] cursor, the direction words, counts with a sign, ALL): words,
// quoted names, numbers and signs only.
func motion(v view) bool {
	named := false
	for _, t := range v[1:] {
		switch {
		case t.kind == tokWord || t.kind == tokQuoted:
			named = true
		case isOther(t, "0"), isOther(t, "-"), isOther(t, "+"):
		default:
			return false
		}
	}
	return named
}

// merge classes a MERGE ("MERGE"). Its rows are chosen by its ON condition,
// which makes it a write by the contract, with one exception: WHEN NOT
// MATCHED BY SOURCE acts on the rows of the target that the condition does
// NOT match (PostgreSQL 17), so a condition that matches nothing reaches every
// row (the second review's H5 deleted every row, checked on the lab's 17.12).
// Its source, between USING and ON, is a query run at once.
func merge(v view) engine.Effect {
	using := v.top(1, "USING")
	if using < 0 {
		return engine.EffectUnknown
	}
	on := v.top(using+1, "ON")
	if on < 0 || changesData(v[using+1:on]) {
		return engine.EffectUnknown
	}
	for i := range v {
		if v.word(i) == "NOT" && v.word(i+1) == "MATCHED" && v.word(i+2) == "BY" && v.word(i+3) == "SOURCE" {
			return engine.EffectDestructive
		}
	}
	return engine.EffectWrite
}

// createModifiers may stand between CREATE [OR REPLACE] and the kind of
// object: CREATE [GLOBAL | LOCAL] {TEMP | TEMPORARY} TABLE, UNLOGGED TABLE,
// UNIQUE INDEX, RECURSIVE VIEW, CONSTRAINT TRIGGER, DEFAULT CONVERSION,
// TRUSTED PROCEDURAL LANGUAGE.
var createModifiers = map[string]bool{
	"GLOBAL": true, "LOCAL": true, "TEMP": true, "TEMPORARY": true, "UNLOGGED": true, "UNIQUE": true,
	"RECURSIVE": true, "CONSTRAINT": true, "DEFAULT": true, "TRUSTED": true, "PROCEDURAL": true,
}

// createdKinds are the objects whose CREATE is structure: "CREATE VIEW",
// "CREATE INDEX", "CREATE SCHEMA" (its elements are tables, views, indexes,
// sequences, triggers and grants, none made from a query), "CREATE SEQUENCE",
// "CREATE TYPE", "CREATE DOMAIN", "CREATE FUNCTION", "CREATE PROCEDURE",
// "CREATE TRIGGER", "CREATE RULE", "CREATE AGGREGATE", "CREATE COLLATION",
// "CREATE STATISTICS", "CREATE POLICY", "CREATE DATABASE", "CREATE CAST",
// "CREATE CONVERSION", "CREATE OPERATOR" (and its CLASS and FAMILY). TABLE,
// MATERIALIZED VIEW and TEXT SEARCH are read in create. Not here, so unknown:
// ROLE, USER, GROUP (accounts), SERVER, USER MAPPING, FOREIGN DATA WRAPPER,
// FOREIGN TABLE, SUBSCRIPTION, PUBLICATION (other servers), TABLESPACE (the
// server's files), EXTENSION (runs the extension's script now), EVENT
// TRIGGER, ACCESS METHOD, LANGUAGE, TRANSFORM.
var createdKinds = map[string]bool{
	"VIEW": true, "INDEX": true, "SCHEMA": true, "SEQUENCE": true, "TYPE": true, "DOMAIN": true,
	"FUNCTION": true, "PROCEDURE": true, "TRIGGER": true, "RULE": true, "AGGREGATE": true,
	"COLLATION": true, "STATISTICS": true, "POLICY": true, "DATABASE": true, "CAST": true,
	"CONVERSION": true, "OPERATOR": true,
}

func create(v view) engine.Effect {
	i := 1
	if v.word(1) == "OR" && v.word(2) == "REPLACE" {
		i = 3
	}
	for createModifiers[v.word(i)] {
		i++
	}
	switch kind := v.word(i); {
	case kind == "TABLE":
		// "CREATE TABLE AS" runs its query now; "CREATE TABLE" alone
		// makes an empty table. AS is a reserved word, so a top-level AS
		// after TABLE is the query's.
		if as := v.top(i+1, "AS"); as >= 0 {
			return madeFrom(v[as+1:])
		}
		return engine.EffectStructure
	case kind == "MATERIALIZED" && v.word(i+1) == "VIEW":
		// "CREATE MATERIALIZED VIEW" runs its query now, unless WITH NO
		// DATA.
		if as := v.top(i+2, "AS"); as >= 0 {
			return madeFrom(v[as+1:])
		}
	case kind == "TEXT" && v.word(i+1) == "SEARCH":
		// "CREATE TEXT SEARCH CONFIGURATION", DICTIONARY, PARSER, TEMPLATE.
		return engine.EffectStructure
	case createdKinds[kind]:
		return engine.EffectStructure
	}
	return engine.EffectUnknown
}

// madeFrom classes a table or materialized view made from a query: structure
// when the query is a query (SELECT, VALUES, TABLE, WITH, or one of them in
// parentheses) that changes no data. CREATE TABLE ... AS EXECUTE runs a
// prepared statement ("CREATE TABLE AS"), and is unknown.
func madeFrom(q view) engine.Effect {
	if changesData(q) {
		return engine.EffectUnknown
	}
	switch q.word(0) {
	case "SELECT", "VALUES", "TABLE", "WITH":
		return engine.EffectStructure
	}
	if q.other(0, "(") {
		return engine.EffectStructure
	}
	return engine.EffectUnknown
}

func alter(v view) engine.Effect {
	switch v.word(1) {
	case "TABLE", "INDEX", "VIEW":
		// "ALTER TABLE", "ALTER INDEX", "ALTER VIEW". ALL IN TABLESPACE
		// moves every relation of the database's tablespace.
		if v.word(2) == "ALL" {
			return engine.EffectUnknown
		}
		return actions(v, v.relation(2), relationAction)
	case "MATERIALIZED":
		// "ALTER MATERIALIZED VIEW".
		if v.word(2) != "VIEW" || v.word(3) == "ALL" {
			return engine.EffectUnknown
		}
		return actions(v, v.relation(3), relationAction)
	case "TYPE":
		return actions(v, v.relation(2), typeAction)
	case "DOMAIN":
		return actions(v, v.relation(2), domainAction)
	case "SEQUENCE":
		// "ALTER SEQUENCE": its options, owner, name and schema. SET
		// UNLOGGED leaves the sequence to be reset by a crash.
		at := v.relation(2)
		if at < 0 || v.has("UNLOGGED") {
			return engine.EffectUnknown
		}
		switch v.word(at) {
		case "AS", "INCREMENT", "MINVALUE", "MAXVALUE", "NO", "START", "RESTART", "CACHE", "CYCLE",
			"OWNED", "OWNER", "RENAME", "SET":
			return engine.EffectStructure
		}
	case "SCHEMA", "DATABASE":
		// "ALTER SCHEMA", "ALTER DATABASE": a new name or owner. ALTER
		// DATABASE's other forms set defaults for every session of the
		// database or who may connect to it.
		if v.name(2) {
			if w := v.word(3); w == "RENAME" || w == "OWNER" {
				return engine.EffectStructure
			}
		}
	case "FUNCTION", "PROCEDURE", "ROUTINE", "AGGREGATE":
		// "ALTER FUNCTION", "ALTER PROCEDURE", "ALTER ROUTINE", "ALTER
		// AGGREGATE": the routine's attributes, name, owner and schema.
		at := v.relation(2)
		if v.other(at, "(") {
			depth := 0
			for ; at < len(v); at++ {
				if isOther(v[at], "(") {
					depth++
				} else if isOther(v[at], ")") {
					if depth--; depth == 0 {
						at++
						break
					}
				}
			}
		}
		switch v.word(at) {
		case "CALLED", "RETURNS", "STRICT", "IMMUTABLE", "STABLE", "VOLATILE", "NOT", "LEAKPROOF",
			"EXTERNAL", "SECURITY", "PARALLEL", "COST", "ROWS", "SUPPORT", "SET", "RESET", "RENAME",
			"OWNER", "NO", "DEPENDS":
			return engine.EffectStructure
		}
	case "TRIGGER", "RULE", "POLICY", "STATISTICS", "COLLATION", "CONVERSION", "OPERATOR":
		// "ALTER TRIGGER", "ALTER RULE", "ALTER POLICY", "ALTER
		// STATISTICS", "ALTER COLLATION", "ALTER CONVERSION", "ALTER
		// OPERATOR" (CLASS, FAMILY): names, owners, schemas and options of
		// definitions; ALTER OPERATOR FAMILY ... DROP removes members.
		if v.has("DROP") {
			return engine.EffectDestructive
		}
		return engine.EffectStructure
	case "TEXT":
		// "ALTER TEXT SEARCH CONFIGURATION", DICTIONARY, PARSER, TEMPLATE.
		// ALTER TEXT SEARCH CONFIGURATION ... DROP MAPPING removes how a
		// kind of token is indexed, as ALTER OPERATOR FAMILY ... DROP
		// removes members (the fourth review's L8).
		if v.word(2) == "SEARCH" {
			if v.has("DROP") {
				return engine.EffectDestructive
			}
			return engine.EffectStructure
		}
	}
	// ALTER SYSTEM (the server's configuration), ROLE, USER, GROUP
	// (accounts: passwords, the right to sign in, their settings), DEFAULT
	// PRIVILEGES, SERVER, USER MAPPING, FOREIGN DATA WRAPPER, FOREIGN TABLE,
	// SUBSCRIPTION, PUBLICATION, TABLESPACE, EXTENSION, EVENT TRIGGER,
	// LANGUAGE, LARGE OBJECT, and everything else.
	return engine.EffectUnknown
}

// actions classes the list of actions of an ALTER statement that starts at
// position at: unknown if one is unknown, else destructive if one is, else
// structure.
func actions(v view, at int, action func(view) engine.Effect) engine.Effect {
	if at < 0 || at >= len(v) {
		return engine.EffectUnknown
	}
	e := engine.EffectStructure
	for _, a := range v.segments(at) {
		switch action(a) {
		case engine.EffectStructure:
		case engine.EffectDestructive:
			e = engine.EffectDestructive
		default:
			return engine.EffectUnknown
		}
	}
	return e
}

// relationAction classes one action of ALTER TABLE, ALTER INDEX, ALTER VIEW or
// ALTER MATERIALIZED VIEW ("ALTER TABLE", PostgreSQL 17, every action of its
// synopsis). Removing anything (DROP ...) is destructive, as is rewriting a
// column's values (ALTER COLUMN ... TYPE, SET EXPRESSION). SET UNLOGGED is
// unknown: the table's rows are then lost at a crash ("CREATE TABLE",
// UNLOGGED).
func relationAction(a view) engine.Effect {
	switch a.word(0) {
	case "ADD", "VALIDATE", "DISABLE", "ENABLE", "FORCE", "CLUSTER", "RESET", "INHERIT", "OF",
		"OWNER", "REPLICA", "RENAME", "ATTACH", "DETACH", "DEPENDS":
		// ADD COLUMN or a constraint, VALIDATE CONSTRAINT, DISABLE and
		// ENABLE a trigger, a rule or row level security, FORCE row level
		// security, CLUSTER ON, RESET (...), INHERIT, OF, OWNER TO, REPLICA
		// IDENTITY, RENAME, ATTACH and DETACH PARTITION, DEPENDS ON
		// EXTENSION.
		return engine.EffectStructure
	case "NOT":
		if a.word(1) == "OF" {
			return engine.EffectStructure
		}
	case "NO":
		switch a.word(1) {
		case "FORCE", "INHERIT", "DEPENDS":
			return engine.EffectStructure
		}
	case "DROP":
		return engine.EffectDestructive
	case "SET":
		switch a.word(1) {
		case "WITHOUT", "ACCESS", "TABLESPACE", "LOGGED", "SCHEMA":
			// SET WITHOUT CLUSTER or OIDS, SET ACCESS METHOD, SET
			// TABLESPACE, SET LOGGED, SET SCHEMA.
			return engine.EffectStructure
		}
		if a.other(1, "(") {
			// SET (storage_parameter = value).
			return engine.EffectStructure
		}
	case "ALTER":
		return columnAction(a[1:])
	}
	return engine.EffectUnknown
}

// columnAction classes ALTER [COLUMN] name ... and ALTER CONSTRAINT of ALTER
// TABLE: [SET DATA] TYPE rewrites every value by a cast or a USING expression
// that may round or cut (checked on the lab's 17.12), SET EXPRESSION AS
// computes a generated column again for every row (the second review's M1),
// and DROP DEFAULT, DROP NOT NULL, DROP EXPRESSION and DROP IDENTITY remove a
// part of the column's definition.
func columnAction(a view) engine.Effect {
	if a.word(0) == "CONSTRAINT" {
		return engine.EffectStructure
	}
	j := 0
	if a.word(0) == "COLUMN" {
		j = 1
	}
	// The column: a name, or a number for an index's column.
	if !a.name(j) && !(j < len(a) && a[j].kind == tokOther && a[j].word == "0") {
		return engine.EffectUnknown
	}
	j++
	switch a.word(j) {
	case "TYPE", "DROP":
		return engine.EffectDestructive
	case "SET":
		switch a.word(j + 1) {
		case "DATA", "EXPRESSION":
			return engine.EffectDestructive
		case "DEFAULT", "NOT", "STATISTICS", "STORAGE", "COMPRESSION", "GENERATED",
			"INCREMENT", "MINVALUE", "MAXVALUE", "START", "CACHE", "CYCLE", "NO":
			// SET DEFAULT, SET NOT NULL, SET STATISTICS, SET STORAGE, SET
			// COMPRESSION, and an identity column's SET GENERATED and
			// sequence options.
			return engine.EffectStructure
		}
		if a.other(j+1, "(") {
			return engine.EffectStructure
		}
	case "ADD", "RESET", "RESTART":
		// ADD GENERATED ... AS IDENTITY, RESET (...), RESTART.
		return engine.EffectStructure
	}
	return engine.EffectUnknown
}

// typeAction classes one action of "ALTER TYPE": ADD ATTRIBUTE, ADD VALUE,
// OWNER TO, RENAME, SET SCHEMA and SET (...) are structure; DROP ATTRIBUTE and
// ALTER ATTRIBUTE ... TYPE change or remove the values of tables of that type.
func typeAction(a view) engine.Effect {
	switch a.word(0) {
	case "ADD", "OWNER", "RENAME":
		return engine.EffectStructure
	case "SET":
		if a.word(1) == "SCHEMA" || a.other(1, "(") {
			return engine.EffectStructure
		}
	case "DROP":
		return engine.EffectDestructive
	case "ALTER":
		if a.word(1) == "ATTRIBUTE" && a.has("TYPE") {
			return engine.EffectDestructive
		}
	}
	return engine.EffectUnknown
}

// domainAction classes the action of "ALTER DOMAIN".
func domainAction(a view) engine.Effect {
	switch a.word(0) {
	case "ADD", "RENAME", "VALIDATE", "OWNER":
		return engine.EffectStructure
	case "SET":
		switch a.word(1) {
		case "DEFAULT", "NOT", "SCHEMA":
			return engine.EffectStructure
		}
	case "DROP":
		return engine.EffectDestructive
	}
	return engine.EffectUnknown
}

// commentKinds are the objects of "COMMENT" (PostgreSQL 17), by their first
// word. A comment changes no data, whatever it is written on.
var commentKinds = map[string]bool{
	"ACCESS": true, "AGGREGATE": true, "CAST": true, "COLLATION": true, "COLUMN": true, "CONSTRAINT": true,
	"CONVERSION": true, "DATABASE": true, "DOMAIN": true, "EXTENSION": true, "EVENT": true, "FOREIGN": true,
	"FUNCTION": true, "INDEX": true, "LARGE": true, "MATERIALIZED": true, "OPERATOR": true, "POLICY": true,
	"PROCEDURAL": true, "LANGUAGE": true, "PROCEDURE": true, "PUBLICATION": true, "ROLE": true,
	"ROUTINE": true, "RULE": true, "SCHEMA": true, "SEQUENCE": true, "SERVER": true, "STATISTICS": true,
	"SUBSCRIPTION": true, "TABLE": true, "TABLESPACE": true, "TEXT": true, "TRANSFORM": true,
	"TRIGGER": true, "TYPE": true, "VIEW": true,
}

func comment(v view) engine.Effect {
	if v.word(1) == "ON" && commentKinds[v.word(2)] && v.top(3, "IS") >= 0 {
		return engine.EffectStructure
	}
	return engine.EffectUnknown
}

// grant classes "GRANT" and "REVOKE". Rights on objects (... ON object TO or
// FROM role) are structure. Without ON the statement gives or takes a role's
// membership, every right of that role at once, and asks. ON PARAMETER gives
// the right to set a parameter of the server (SET, ALTER SYSTEM), and asks.
func grant(v view) engine.Effect {
	on := v.top(1, "ON")
	if on < 0 {
		return engine.EffectUnknown
	}
	switch v.word(on + 1) {
	case "PARAMETER":
		return engine.EffectUnknown
	case "TABLE", "SEQUENCE", "DATABASE", "DOMAIN", "FUNCTION", "PROCEDURE", "ROUTINE", "SCHEMA", "TYPE",
		"ALL", "LANGUAGE", "LARGE", "FOREIGN", "TABLESPACE":
		return engine.EffectStructure
	}
	if v.name(on + 1) {
		// A table's name: the word TABLE may be left out.
		return engine.EffectStructure
	}
	return engine.EffectUnknown
}

// unquotedName returns a name token's name in lower case: a word as written, a
// quoted name without its quotes, a doubled quote inside it written once. Case
// is folded for quoted names too, which may only ask more.
func unquotedName(t token) string {
	if t.kind == tokQuoted && len(t.word) >= 2 {
		return strings.ToLower(strings.ReplaceAll(t.word[1:len(t.word)-1], `""`, `"`))
	}
	return strings.ToLower(t.word)
}

// systemRelations reports whether a statement that changes rows (INSERT,
// UPDATE, DELETE, MERGE) names a relation of the server's own catalogues: one
// qualified with pg_catalog or information_schema, or one written without a
// schema whose name starts with pg_, which the server looks up in pg_catalog
// first ("The System Catalog Schema": pg_catalog is searched before the
// schemas of search_path unless it is named in it). Their rows are the
// database's definitions, roles and rights ("System Catalogs"). A U&"" name
// may spell any name and counts too. The fourth review's L6 named the other
// engine's; here a superuser's, or allow_system_table_mods', change of
// pg_authid or pg_largeobject ran as a write. A name of the form pg_ that is
// a function (followed by "(") or a schema (followed by ".") does not count;
// a column so named does, which may only ask more.
func systemRelations(v view) bool {
	for i, t := range v {
		if t.kind == tokQuoted && t.unicode {
			return true
		}
		if !v.name(i) {
			continue
		}
		name := unquotedName(t)
		if v.other(i+1, ".") {
			if name == "pg_catalog" || name == "information_schema" {
				return true
			}
			continue
		}
		if strings.HasPrefix(name, "pg_") && !v.other(i-1, ".") && !v.other(i+1, "(") {
			return true
		}
	}
	return false
}

// laterSettings are the settings whose change makes later statements of the
// session do what their text does not say ("Server Configuration": "Client
// Connection Defaults" and "Developer Options", PostgreSQL 17):
// session_replication_role set to replica fires no ordinary trigger and no
// foreign key's check, so rows break the constraints the tables state;
// zero_damaged_pages destroys the rows of a damaged page as it reads it;
// allow_system_table_mods lets statements change the system catalogues;
// ignore_checksum_failure and ignore_system_indexes read damaged pages and
// ignore the catalogues' indexes. The fourth review's L7. A SET, SET SESSION,
// SET LOCAL or RESET of one asks, as does set_config of one (setConfig).
var laterSettings = map[string]bool{
	"session_replication_role": true, "zero_damaged_pages": true, "allow_system_table_mods": true,
	"ignore_checksum_failure": true, "ignore_system_indexes": true,
}

// laterSetting reports whether a SET or RESET names a setting of laterSettings.
func laterSetting(v view) bool {
	for i, t := range v {
		if v.name(i) && laterSettings[unquotedName(t)] {
			return true
		}
	}
	return false
}

// setConfig classes a call of set_config(name, value, is_local) at token i
// ("Configuration Settings Functions"): a change of the session, unless the
// name is a setting of laterSettings, or is not a plain string of letters,
// digits, "_" and "." that this file can read (an expression may compute any
// name), which asks. A call without arguments sets nothing (the server refuses
// it).
func setConfig(tokens []token, i int) engine.Effect {
	if i+2 < len(tokens) && isOther(tokens[i+2], ")") {
		return engine.EffectSession
	}
	if i+3 >= len(tokens) {
		return engine.EffectUnknown
	}
	arg := tokens[i+2]
	if arg.kind != tokString || len(arg.word) < 2 || arg.word[0] != '\'' ||
		!(isOther(tokens[i+3], ",") || isOther(tokens[i+3], ")")) {
		return engine.EffectUnknown
	}
	name := arg.word[1 : len(arg.word)-1]
	for j := 0; j < len(name); j++ {
		c := name[j]
		if !(c == '_' || c == '.' || isDigit(c) || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return engine.EffectUnknown
		}
	}
	if laterSettings[strings.ToLower(name)] {
		return engine.EffectUnknown
	}
	return engine.EffectSession
}

// condition reports whether an UPDATE or DELETE has a WHERE clause of its own:
// the word WHERE outside parentheses, not as a name (after a point, as in
// t.where, or after AS, as in RETURNING a AS where) and not as the last word.
func condition(tokens []token) bool {
	depth := 0
	for i, t := range tokens {
		if t.kind == tokOther {
			if t.word == "(" {
				depth++
			} else if t.word == ")" && depth > 0 {
				depth--
			}
			continue
		}
		if depth > 0 || !isWord(t, "WHERE") || i == 0 || i == len(tokens)-1 {
			continue
		}
		if prev := tokens[i-1]; isOther(prev, ".") || isWord(prev, "AS") {
			continue
		}
		return true
	}
	return false
}
