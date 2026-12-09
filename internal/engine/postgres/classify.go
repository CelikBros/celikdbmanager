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

// qualified reads a name of one or more parts from position i: part {. part},
// each part a word or a quoted name. A name is qualified by its schema, and
// may be by its database too, database.schema.name, for a relation, a column's
// relation, a function or a type ("Identifiers and Key Words", "Column
// References", "Function Calls"; the database must be the one connected to).
// It returns the positions of the parts, none when no name stands at i, and
// the position after the name. A name that ends in a point followed by
// something else (schema.+, an operator qualified by its schema, "Operator
// Invocation") ends before that point. It is the one place this file reads a
// qualified name (the eighth review's C2 and H1: the database part of
// postgres.pg_catalog.pg_authid let a catalogue through as a write).
func (v view) qualified(i int) (parts []int, end int) {
	if !v.name(i) {
		return nil, i
	}
	parts = []int{i}
	i++
	for v.other(i, ".") && v.name(i+1) {
		parts = append(parts, i+1)
		i += 2
	}
	return parts, i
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
	parts, end := v.qualified(i)
	if len(parts) == 0 {
		return -1
	}
	if v.other(end, "*") {
		end++
	}
	return end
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
		if changesData(v[1:]) {
			return engine.EffectUnknown
		}
		return engine.EffectWrite
	case "MERGE":
		return merge(v)
	case "UPDATE", "DELETE":
		// "UPDATE", "DELETE". A WITH in front makes the first word WITH.
		if changesData(v[1:]) {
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
		// SET SESSION, SET LOCAL and RESET alike, and so does a search path
		// that names a system schema (systemPath).
		if v.name(1) && !laterSetting(v) && !systemPath(v) {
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
	// GRANT and REVOKE (the fifth review's H3: GRANT SELECT ON pg_authid and
	// GRANT EXECUTE ON FUNCTION pg_read_file read as changes of structure;
	// rights are changed rarely and each change matters, so every one asks),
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
//
// ANALYZE (or ANALYSE) runs the statement. It is never a read here, and that
// rests on two checks only: it is not in explainOptions, and in the old form
// only VERBOSE may stand before the statement. A search for the word anywhere
// in the statement was dropped in the sixth round: no test could tell it from
// those two (the sixth review's mutation of it survived), and it made a column
// named analyze in the query ask.
func explain(v view) engine.Effect {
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

// createdKinds are the objects whose CREATE is structure as a whole: "CREATE
// VIEW", "CREATE INDEX", "CREATE SEQUENCE", "CREATE DOMAIN", "CREATE
// TRIGGER", "CREATE RULE", "CREATE AGGREGATE", "CREATE COLLATION", "CREATE
// STATISTICS", "CREATE POLICY", "CREATE CONVERSION", "CREATE OPERATOR". What
// of them reaches outside the database or runs code: a trigger, a rule, a
// policy, a domain's CHECK and a view run what they name later (a definition
// that runs later); an aggregate, a conversion and an operator name functions
// that exist already; a collation names a locale of the server's library;
// none names a file, a library, another server or an account. TABLE,
// MATERIALIZED VIEW, TEXT SEARCH, SCHEMA, FUNCTION, PROCEDURE, TYPE, CAST,
// DATABASE and OPERATOR CLASS and FAMILY are read in create. Not here, so
// unknown: ROLE, USER, GROUP (accounts), SERVER, USER MAPPING, FOREIGN DATA
// WRAPPER, FOREIGN TABLE, SUBSCRIPTION, PUBLICATION (other servers),
// TABLESPACE (the server's files), EXTENSION (runs the extension's script
// now), EVENT TRIGGER, ACCESS METHOD, LANGUAGE, TRANSFORM, ASSERTION.
var createdKinds = map[string]bool{
	"VIEW": true, "INDEX": true, "SEQUENCE": true, "DOMAIN": true, "TRIGGER": true, "RULE": true,
	"AGGREGATE": true, "COLLATION": true, "STATISTICS": true, "POLICY": true, "CONVERSION": true,
	"OPERATOR": true,
}

// What reaches outside the database or runs code, kind by recognised kind (the
// fifth review's completeness audit; kinds_test.go lists every kind of the
// grammar, and the tables of classify_test.go hold each clause below):
//   - CREATE TABLE: a query after AS runs now (madeFrom: one that changes
//     data asks); TABLESPACE, USING and PARTITION OF name a tablespace, an
//     access method and a table that exist already; a foreign table is CREATE
//     FOREIGN TABLE, which asks; LIKE and REFERENCES of a catalogue ask
//     (systemObjects).
//   - CREATE INDEX: its expressions and its WHERE call functions for every
//     row now, functions that must be IMMUTABLE ("CREATE INDEX"), as a query
//     calls them; a call of the acting list asks (calls).
//   - CREATE VIEW, MATERIALIZED VIEW, RULE, TRIGGER, POLICY, DOMAIN: a
//     definition that runs later; a materialized view's query runs now
//     (madeFrom).
//   - CREATE FUNCTION, PROCEDURE: LANGUAGE c, internal, any untrusted or
//     unknown language, and the AS 'file', 'symbol' form ask
//     (routineDefinition).
//   - CREATE TYPE: a base type (C functions) asks; ALTER TYPE ... SET (...)
//     asks (typeAction).
//   - CREATE CAST: WITH FUNCTION asks.
//   - CREATE DATABASE: every option asks.
//   - CREATE SCHEMA: every element asks (schema).
//   - CREATE TEXT SEARCH: PARSER and TEMPLATE ask.
//   - ALTER TABLE: OPTIONS, SET UNLOGGED and ALL IN TABLESPACE ask (alter,
//     relationAction).
//   - COMMENT ON, REFRESH, REINDEX, CLUSTER, VACUUM, ANALYZE: none reaches
//     outside; REFRESH runs a materialized view's query, which was classed
//     when it was made.
//   - SELECT, INSERT, UPDATE, DELETE, MERGE: calls of the acting list
//     (calls), and data-changing queries inside them (changesData).
func create(v view) engine.Effect {
	i := 1
	replace := v.word(1) == "OR" && v.word(2) == "REPLACE"
	if replace {
		i = 3
	}
	for createModifiers[v.word(i)] {
		i++
	}
	if replace && (v.word(i) == "VIEW" || v.word(i) == "TRIGGER") {
		// CREATE OR REPLACE VIEW sets the view's options and check option
		// to what the statement says, and none when it says none ("CREATE
		// VIEW": the new definition replaces the old): the eighth review's
		// H2 dropped security_invoker that way, and a role refused the
		// table read it through the view; on the lab's 17.12
		// security_barrier and WITH CHECK OPTION went too. CREATE OR REPLACE
		// TRIGGER switched a disabled trigger on (pg_trigger.tgenabled D to
		// O, on the lab's 17.12), which ALTER TABLE ... ENABLE TRIGGER asks
		// for (changesRights). Neither statement can say what it replaces,
		// so both ask, always. CREATE OR REPLACE FUNCTION, PROCEDURE and
		// AGGREGATE keep the owner, the rights and the comment and reset the
		// rest to what the statement says ("CREATE FUNCTION": "the ownership
		// and permissions of the function do not change. All other function
		// properties are assigned the values specified or implied in the
		// command"): SECURITY DEFINER and the routine's SET clauses went when
		// not written again, which narrows, and writing them again asks
		// already (changesRights, routineSetting). CREATE OR REPLACE RULE
		// kept a disabled rule disabled. Checked on the lab's 17.12
		// (TestTheEighthReviewsStatementsAsk).
		return engine.EffectUnknown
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
		// "CREATE TEXT SEARCH CONFIGURATION" and "CREATE TEXT SEARCH
		// DICTIONARY": a configuration copies or names parsers and
		// dictionaries that exist; a dictionary names a template that exists
		// and files of the server's tsearch_data folder by a plain name
		// ("Dictionaries": the name may hold no path). A PARSER and a
		// TEMPLATE name functions written in C and need the superuser
		// ("CREATE TEXT SEARCH PARSER", "CREATE TEXT SEARCH TEMPLATE"), as a
		// base type does: they ask.
		if w := v.word(i + 2); w == "CONFIGURATION" || w == "DICTIONARY" {
			return engine.EffectStructure
		}
	case kind == "SCHEMA":
		return schema(v, i+1)
	case kind == "FUNCTION" || kind == "PROCEDURE":
		return routineDefinition(v, i+1)
	case kind == "TYPE":
		// "CREATE TYPE": a composite, enum or range type (AS ...) and a shell
		// type (the name alone) are structure. A base type, name ( INPUT =
		// ..., OUTPUT = ... ), is made of functions written in C and needs
		// the superuser: it asks.
		at := v.relation(i + 1)
		if at == len(v) || v.word(at) == "AS" {
			return engine.EffectStructure
		}
	case kind == "CAST":
		// "CREATE CAST": WITHOUT FUNCTION and WITH INOUT convert by the
		// types' own forms; WITH FUNCTION runs a function for every value
		// converted, implicitly where the cast is AS IMPLICIT, and asks.
		withFunction := false
		for j := range v {
			withFunction = withFunction || (v.word(j) == "WITH" && v.word(j+1) == "FUNCTION")
		}
		if !withFunction {
			return engine.EffectStructure
		}
	case kind == "DATABASE":
		// "CREATE DATABASE" name: a copy of template1. Every option (a
		// template to copy, a strategy, a locale, a tablespace, an owner, a
		// connection limit, OID) asks.
		if v.name(i+1) && i+2 == len(v) {
			return engine.EffectStructure
		}
	case kind == "OPERATOR" && (v.word(i+1) == "CLASS" || v.word(i+1) == "FAMILY"):
		// "CREATE OPERATOR CLASS", "CREATE OPERATOR FAMILY": the support
		// functions of an index method, run by the server for every index
		// that uses them. They ask.
		return engine.EffectUnknown
	case createdKinds[kind]:
		return engine.EffectStructure
	}
	return engine.EffectUnknown
}

// schema classes "CREATE SCHEMA" from position i: [IF NOT EXISTS] name
// [AUTHORIZATION role], or [IF NOT EXISTS] AUTHORIZATION role. A schema element
// after them (CREATE TABLE, CREATE VIEW, CREATE INDEX, CREATE SEQUENCE, CREATE
// TRIGGER, GRANT) asks: the fifth review's M1, CREATE SCHEMA s GRANT ALTER
// SYSTEM ON PARAMETER work_mem TO x, read as a change of structure.
func schema(v view, i int) engine.Effect {
	if v.word(i) == "IF" && v.word(i+1) == "NOT" && v.word(i+2) == "EXISTS" {
		i += 3
	}
	if v.word(i) != "AUTHORIZATION" {
		if !v.name(i) {
			return engine.EffectUnknown
		}
		i++
	}
	if v.word(i) == "AUTHORIZATION" {
		if !v.name(i + 1) {
			return engine.EffectUnknown
		}
		i += 2
	}
	if i != len(v) {
		return engine.EffectUnknown
	}
	return engine.EffectStructure
}

// safeLanguages are the languages a function or procedure may be written in
// without asking: SQL and PL/pgSQL, which run statements of the database and
// nothing outside it ("Procedural Languages": both are trusted, and neither
// reaches a file, a program or another server but through functions of the
// server, which are classed where they are called). C and internal load or
// name code of the server ("C-Language Functions", "Internal Functions"); the
// untrusted languages (plpython3u, plperlu, pltclu, and those of other
// packages) run code with the server's rights outside the database.
var safeLanguages = map[string]bool{"sql": true, "plpgsql": true}

// routineDefinition classes "CREATE FUNCTION" and "CREATE PROCEDURE" from
// position i, after the kind (the fifth review's M2: CREATE FUNCTION ... AS
// '$libdir/pgcrypto', 'sym' LANGUAGE c loaded a library of the server as a
// change of structure). Structure when every LANGUAGE outside parentheses
// names a language of safeLanguages (a word, a quoted name or a string, in any
// case), no AS stands before two strings ('file', 'symbol': "CREATE
// FUNCTION", obj_file and link_symbol), and either a language is named or the
// body is written in SQL itself (BEGIN ATOMIC ... END, or RETURN expression),
// which is LANGUAGE sql by the grammar. Any other form asks.
func routineDefinition(v view, i int) engine.Effect {
	if routineSetting(v, i) {
		return engine.EffectUnknown
	}
	named, sqlBody := false, false
	depth := 0
	for j := i; j < len(v); j++ {
		switch {
		case isOther(v[j], "("):
			depth++
		case isOther(v[j], ")"):
			if depth > 0 {
				depth--
			}
		case depth > 0:
		case isWord(v[j], "LANGUAGE"):
			if j+1 >= len(v) {
				return engine.EffectUnknown
			}
			lang := v[j+1]
			var name string
			switch {
			case lang.kind == tokWord, lang.kind == tokQuoted && !lang.unicode:
				name = unquotedName(lang)
			case lang.kind == tokString && len(lang.word) >= 2 && lang.word[0] == '\'':
				name = strings.ToLower(lang.word[1 : len(lang.word)-1])
			}
			if !safeLanguages[name] {
				return engine.EffectUnknown
			}
			named = true
		case isWord(v[j], "AS"):
			if j+2 < len(v) && v[j+1].kind == tokString && isOther(v[j+2], ",") {
				return engine.EffectUnknown
			}
		case isWord(v[j], "BEGIN") && v.word(j+1) == "ATOMIC", isWord(v[j], "RETURN"):
			sqlBody = true
		}
	}
	if !named && !sqlBody {
		return engine.EffectUnknown
	}
	return engine.EffectStructure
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

// alter classes ALTER by its kind (alterKind). A change of structure of an
// object of serverKinds named without a schema asks (serverKinds); one that
// removes or rewrites is destructive whatever its name.
func alter(v view) engine.Effect {
	e := alterKind(v)
	if at := serverKindName(v, 1); e == engine.EffectStructure && at >= 0 && !inSchema(v, at) {
		return engine.EffectUnknown
	}
	return e
}

func alterKind(v view) engine.Effect {
	switch v.word(1) {
	case "TABLE", "INDEX", "VIEW":
		// "ALTER TABLE", "ALTER INDEX", "ALTER VIEW". ALL IN TABLESPACE
		// moves every relation of the database's tablespace.
		if v.word(2) == "ALL" {
			return engine.EffectUnknown
		}
		if v.word(1) == "INDEX" {
			return actions(v, v.relation(2), indexAction)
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
		if routineSetting(v, at) {
			return engine.EffectUnknown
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
		// OPERATOR": names, owners, schemas and options of definitions.
		// ALTER OPERATOR CLASS and FAMILY change the support functions of
		// an index method, and ask as their CREATE does (create).
		if v.word(1) == "OPERATOR" && (v.word(2) == "CLASS" || v.word(2) == "FAMILY") {
			return engine.EffectUnknown
		}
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
	case "ADD", "VALIDATE", "DISABLE", "ENABLE", "FORCE", "CLUSTER", "RESET", "OF",
		"OWNER", "REPLICA", "RENAME", "DEPENDS":
		// ADD COLUMN or a constraint, VALIDATE CONSTRAINT, DISABLE and
		// ENABLE a trigger, a rule or row level security, FORCE row level
		// security, CLUSTER ON, RESET (...), OF, OWNER TO, REPLICA
		// IDENTITY, RENAME, DEPENDS ON EXTENSION.
		//
		// INHERIT, NO INHERIT, ATTACH PARTITION and DETACH PARTITION ask
		// (the seventh review's finding 3): a query of a parent reads the
		// rows of its children and partitions under the parent's row level
		// security, not theirs ("Row Security Policies"; checked on the
		// lab's 17.12, TestTheSeventhReviewsChangesAsk: a role that row level
		// security kept from every row of a table read them through a parent
		// after INHERIT and after ATTACH PARTITION), and NO INHERIT and
		// DETACH PARTITION take a table's rows out of the parent's.
		return engine.EffectStructure
	case "NOT":
		if a.word(1) == "OF" {
			return engine.EffectStructure
		}
	case "NO":
		switch a.word(1) {
		case "FORCE", "DEPENDS":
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

// indexAction classes one action of "ALTER INDEX": ATTACH PARTITION of an
// index attaches the index of a partition to the parent's index and moves no
// row; the other actions are read as ALTER TABLE's.
func indexAction(a view) engine.Effect {
	if a.word(0) == "ATTACH" && a.word(1) == "PARTITION" {
		return engine.EffectStructure
	}
	return relationAction(a)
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
// OWNER TO, RENAME and SET SCHEMA are structure; DROP ATTRIBUTE and ALTER
// ATTRIBUTE ... TYPE change or remove the values of tables of that type. SET
// (...) changes a base type's functions (SEND, RECEIVE, TYPMOD_IN, ANALYZE,
// SUBSCRIPT: "ALTER TYPE"), which CREATE TYPE of a base type asks about
// (create), and asks too (the fifth review's completeness audit).
func typeAction(a view) engine.Effect {
	switch a.word(0) {
	case "RENAME":
		// RENAME VALUE changes what every stored value of the enum reads
		// as, in every table ("ALTER TYPE"; the seventh review's finding 4,
		// checked on the lab's 17.12).
		if a.word(1) == "VALUE" {
			return engine.EffectDestructive
		}
		return engine.EffectStructure
	case "ADD", "OWNER":
		return engine.EffectStructure
	case "SET":
		if a.word(1) == "SCHEMA" {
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
	if v.word(1) != "ON" || !commentKinds[v.word(2)] || v.top(3, "IS") < 0 {
		return engine.EffectUnknown
	}
	if at := serverKindName(v, 2); at >= 0 && !inSchema(v, at) {
		return engine.EffectUnknown
	}
	switch v.word(2) {
	case "CAST", "LANGUAGE", "PROCEDURAL", "ACCESS", "EXTENSION":
		// Objects without a schema of which the server has its own: the
		// casts between its types, the languages internal, c, sql and
		// plpgsql, its access methods, the extension plpgsql (on the lab's
		// 17.12). A comment names them by name alone.
		return engine.EffectUnknown
	}
	return engine.EffectStructure
}

// serverKinds are the kinds of object whose ALTER or COMMENT ON names the
// object by a name that may be the server's own: kinds of which pg_catalog
// holds objects whose names do not start with pg_ (on the lab's 17.12:
// pg_proc, functions, procedures and aggregates, 2896; pg_type, types, 318,
// and information_schema's domains; pg_collation 878; pg_operator 799;
// pg_conversion 128; text search configurations 29, dictionaries 29, parsers
// 1 and templates 5; operator classes 172 and families 141, whose ALTER asks
// already). Relations of pg_catalog and pg_toast all start with pg_ (none
// that does not, on the lab's 17.12), and systemObjects counts those. An
// unqualified name is looked up in pg_catalog first ("The System Catalog
// Schema"), so ALTER FUNCTION lower(text) RENAME, ALTER AGGREGATE count(*),
// ALTER TYPE int4, ALTER COLLATION "C" and ALTER TEXT SEARCH CONFIGURATION
// english changed the server's own objects as changes of structure (the
// seventh review's finding 2, checked on the lab's 17.12). No list of the
// server's names is kept, as it would belong to one version: such a
// statement asks unless the name is qualified with a schema that is not a
// system schema (inSchema).
var serverKinds = map[string]bool{
	"FUNCTION": true, "PROCEDURE": true, "ROUTINE": true, "AGGREGATE": true, "TYPE": true, "DOMAIN": true,
	"COLLATION": true, "CONVERSION": true, "OPERATOR": true,
}

// serverKindName returns the position of the object's name in an ALTER or
// COMMENT ON whose kind, at position i, is one of serverKinds or a TEXT
// SEARCH kind, or -1.
func serverKindName(v view, i int) int {
	switch {
	case v.word(i) == "TEXT" && v.word(i+1) == "SEARCH":
		return i + 3
	case v.word(i) == "OPERATOR" && (v.word(i+1) == "CLASS" || v.word(i+1) == "FAMILY"):
		return i + 2
	case serverKinds[v.word(i)]:
		return i + 1
	}
	return -1
}

// inSchema reports whether the name at position i is qualified, and none of
// its qualifiers (the schema, and the database before it) is a system schema
// or a name this file cannot read: schema.name, database.schema.name, or
// schema.operator (qualified).
func inSchema(v view, i int) bool {
	parts, end := v.qualified(i)
	qualifiers := parts
	if !v.other(end, ".") || end+1 >= len(v) {
		if len(parts) < 2 {
			return false
		}
		qualifiers = parts[:len(parts)-1]
	}
	if len(qualifiers) == 0 {
		return false
	}
	for _, p := range qualifiers {
		if v[p].unicode || systemSchemas[unquotedName(v[p])] {
			return false
		}
	}
	return true
}

// systemPath reports whether a SET (SET SESSION, SET LOCAL) of search_path, or
// SET SCHEMA, its other spelling ("SET"), names a system schema, or a value
// this file cannot read as plain names (systemPathText). With a system schema
// in the search path an unqualified name that is new is made there and one
// that exists is found there first: after SET search_path = pg_catalog a
// CREATE OR REPLACE FUNCTION upper(text) replaced the built-in function, and
// after SET search_path = information_schema an ALTER VIEW tables RENAME and a
// DELETE FROM sql_features changed the information schema (the seventh
// review's finding 2, checked on the lab's 17.12). pg_temp is not a system
// schema. A routine's own SET search_path (CREATE FUNCTION ... SET
// search_path = pg_catalog, pg_temp, the recommended hardening: "CREATE
// FUNCTION", "Writing SECURITY DEFINER Functions Safely") is not a SET
// statement and does not ask for that.
func systemPath(v view) bool {
	i := 1
	if w := v.word(1); w == "SESSION" || w == "LOCAL" {
		i = 2
	}
	switch {
	case v.word(i) == "SCHEMA":
	case v.name(i) && unquotedName(v[i]) == "search_path":
	default:
		return false
	}
	for _, t := range v[i+1:] {
		switch {
		case t.unicode:
			return true
		case t.kind == tokWord || t.kind == tokQuoted:
			if systemSchemas[unquotedName(t)] {
				return true
			}
		case t.kind == tokString:
			if systemPathText(t) {
				return true
			}
		}
	}
	return false
}

// systemPathText reports whether a string given as a search path may name a
// system schema: a plain '...' string whose text holds the name of one in any
// case, or any other string (E'...', $$...$$, or one with a backslash, which
// an escape may turn into any letter), which this file does not read.
func systemPathText(t token) bool {
	if len(t.word) < 2 || t.word[0] != '\'' || strings.ContainsRune(t.word, '\\') {
		return true
	}
	text := strings.ToLower(t.word)
	for name := range systemSchemas {
		if strings.Contains(text, name) {
			return true
		}
	}
	return false
}

// routineSetting reports whether a CREATE or ALTER of a function, procedure or
// routine, from position from on, holds a SET clause of a setting of
// laterSettings, or of a name this file cannot read (U&"..."), in any of its
// forms, quoted or not: SET name {TO | =} value, SET name FROM CURRENT
// ("CREATE FUNCTION", "ALTER FUNCTION"). The setting holds while the routine
// runs, for whoever calls it: a routine with SET session_replication_role =
// replica let a SELECT that called it insert a row that broke a foreign key
// (the seventh review's finding 6, checked on the lab's 17.12).
func routineSetting(v view, from int) bool {
	depth := 0
	for j := max(from, 0); j < len(v); j++ {
		switch {
		case isOther(v[j], "("):
			depth++
		case isOther(v[j], ")"):
			if depth > 0 {
				depth--
			}
		case depth == 0 && isWord(v[j], "SET") && j+1 < len(v):
			if n := v[j+1]; n.unicode || (v.name(j+1) && laterSettings[unquotedName(n)]) {
				return true
			}
		}
	}
	return false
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

// systemSchemas are the server's own schemas: pg_catalog (the system
// catalogues: roles, rights, definitions), information_schema (views over
// them) and pg_toast (the out-of-line values of every table) ("The System
// Catalog Schema", "The Information Schema", "TOAST").
var systemSchemas = map[string]bool{"pg_catalog": true, "information_schema": true, "pg_toast": true}

// callBefore are the words after which a name followed by "(" is a call of a
// function, in a query or an expression ("Value Expressions", "Function
// Calls", "SELECT"): the lists of a SELECT and of RETURNING, FROM and JOIN (a
// function in FROM), USING (a function as the source of DELETE and MERGE, an
// expression in ALTER COLUMN TYPE; an index's method is a name of one part,
// "CREATE INDEX"), the conditions (WHERE, HAVING, the words of CASE and of the
// predicates), ORDER BY and GROUP BY, LIMIT and OFFSET, a column's DEFAULT and
// a function body's RETURN. ON is not one of them: CREATE INDEX i ON s.t (a)
// names a table and its columns. After any other word a name followed by "(" is
// taken for an object followed by a list (INSERT INTO t (a), CREATE TABLE IF
// NOT EXISTS t (a int), ALTER FUNCTION f(int), REFERENCES t (a)), which may
// only ask more: the eighth review's C2 found CREATE TABLE IF NOT EXISTS
// information_schema.x (a int) taken for a call, when the list held the words
// before an object instead.
var callBefore = map[string]bool{
	"SELECT": true, "RETURNING": true, "FROM": true, "JOIN": true, "LATERAL": true, "WHERE": true, "HAVING": true,
	"AND": true, "OR": true, "NOT": true, "CASE": true, "WHEN": true, "THEN": true, "ELSE": true, "IN": true,
	"IS": true, "BETWEEN": true, "LIKE": true, "ILIKE": true, "SIMILAR": true, "ESCAPE": true, "DISTINCT": true,
	"ALL": true, "ANY": true, "SOME": true, "BY": true, "LIMIT": true, "OFFSET": true, "DEFAULT": true,
	"RETURN": true, "USING": true,
}

// isCall reports whether the name from start to end is called: followed by
// "(", after a word of callBefore or after an operator, a comma or an opening
// parenthesis. A point before it makes it a part of a longer name; a closing
// parenthesis, a number or a string before it is not where a call stands.
func isCall(v view, start, end int) bool {
	if !v.other(end, "(") || start == 0 {
		return false
	}
	switch prev := v[start-1]; prev.kind {
	case tokOther:
		switch prev.word {
		case ".", ")", "]", "0", ";":
			return false
		}
		return true
	case tokWord:
		return callBefore[prev.word]
	}
	return false
}

// systemObjects reports whether a statement names an object of the server's
// own catalogues anywhere in its text, a query inside it included: a name of
// which any part, the database's, the schema's or the object's, however
// quoted, is a schema of systemSchemas (pg_catalog.pg_authid,
// postgres.pg_catalog.pg_authid, "postgres"."information_schema"."t", the
// schema itself in ALTER SCHEMA information_schema), or a name of one part
// that starts with pg_, which the server looks up in pg_catalog first ("The
// System Catalog Schema": pg_catalog is searched before the schemas of
// search_path unless it is named in it). Every name is read whole by
// qualified, wherever it stands: after IF [NOT] EXISTS, ONLY, CONCURRENTLY or
// any other word, inside a list of names, as the relation of a column. A
// U&"" name may spell any name and counts too. A name that is called
// (isCall), qualified with pg_catalog or not, is a call of a built-in
// function, which acting classes, and does not count; a schema named pg_
// (pg_temp.t) does not count; a column or a type so named (pg_lsn) does,
// which may only ask more.
//
// classify makes every statement of class write, structure or destructive
// that names one ask (the fifth review's M3 and L1): RENAME and ALTER of a
// catalogue, a view over pg_authid through which an UPDATE made a role
// superuser, an INSERT ... SELECT that copies one. Reads stay reads. The
// limit: an update through a view made earlier names only the view, and
// nothing in its text tells.
func systemObjects(v view) bool {
	own := routinePath(v)
	for i, t := range v {
		if t.kind == tokQuoted && t.unicode {
			return true
		}
		if own[i] || !v.name(i) || v.other(i-1, ".") {
			continue
		}
		parts, end := v.qualified(i)
		if isCall(v, i, end) {
			continue
		}
		for _, p := range parts {
			if systemSchemas[unquotedName(v[p])] {
				return true
			}
		}
		if len(parts) == 1 && !v.other(end, ".") && strings.HasPrefix(unquotedName(t), "pg_") {
			return true
		}
	}
	return false
}

// routinePath returns the positions of the schemas a CREATE or ALTER of a
// function, procedure or routine names in its own SET search_path clause:
// SET search_path = pg_catalog, pg_temp is the recommended hardening of a
// routine ("CREATE FUNCTION", "Writing SECURITY DEFINER Functions Safely"),
// holds only while the routine runs, and does not count as naming the
// server's objects (the seventh review's decision on finding 2).
func routinePath(v view) map[int]bool {
	first, kind := v.word(0), v.word(1)
	if first == "CREATE" && kind == "OR" {
		kind = v.word(3)
	}
	if (first != "CREATE" && first != "ALTER") || (kind != "FUNCTION" && kind != "PROCEDURE" && kind != "ROUTINE") {
		return nil
	}
	out := map[int]bool{}
	for j := 0; j+2 < len(v); j++ {
		if !isWord(v[j], "SET") || !v.name(j+1) || v[j+1].unicode || unquotedName(v[j+1]) != "search_path" ||
			!(v.word(j+2) == "TO" || v.other(j+2, "=")) {
			continue
		}
		for k := j + 3; k < len(v) && (v.name(k) || v[k].kind == tokString); k += 2 {
			out[k] = true
			if !v.other(k+1, ",") {
				break
			}
		}
	}
	return out
}

// laterSettings are the settings whose change asks (the sixth review's J, a
// rule for both drivers): a setting that only a privileged user may change,
// and a setting that switches off a check the server otherwise makes. A SET,
// SET SESSION, SET LOCAL or RESET of one asks, as does set_config of one
// (setConfig).
//
// The privileged ones are those of context superuser in pg_settings of the
// lab's PostgreSQL 17.12 ("pg_settings": "superuser: These settings can be
// set ... by superusers and users with the appropriate SET privilege"), 48 of
// them, among them session_replication_role (replica fires no ordinary
// trigger and no foreign key's check, the fourth review's L7),
// zero_damaged_pages (destroys the rows of a damaged page as it reads it),
// allow_system_table_mods (statements may change the system catalogues),
// ignore_checksum_failure, the log_ and track_ settings that keep the
// session's work out of the server's log and statistics, and
// session_preload_libraries and dynamic_library_path, which load code.
// TestEveryPrivilegedSettingAsks fails when the server knows one more.
// ignore_system_indexes (context backend: set only at the start of a
// connection) is held too. check_function_bodies off makes CREATE FUNCTION
// skip the check of the body ("Client Connection Defaults"), so it asks
// although any user may set it. PostgreSQL 18 adds three of context
// superuser (pg_settings of 18.7 on the second lab machine; "Server
// Configuration" of 18: extension_control_path, where CREATE EXTENSION looks
// for an extension's files, log_lock_failures and track_cost_delay_timing);
// a server before 18 has no setting of these names and refuses a SET of them.
var laterSettings = map[string]bool{
	"allow_in_place_tablespaces": true, "allow_system_table_mods": true, "backtrace_functions": true,
	"commit_delay": true, "composite_type_mismatch": true, "compute_query_id": true, "deadlock_timeout": true,
	"debug_discard_caches": true, "dynamic_library_path": true, "event_triggers": true,
	"extension_destdir": true, "ignore_checksum_failure": true, "jit_dump_bitcode": true, "lc_messages": true,
	"lo_compat_privileges": true, "log_duration": true, "log_error_verbosity": true, "log_executor_stats": true,
	"log_lock_waits": true, "log_min_duration_sample": true, "log_min_duration_statement": true,
	"log_min_error_statement": true, "log_min_messages": true, "log_parameter_max_length": true,
	"log_parser_stats": true, "log_planner_stats": true, "log_replication_commands": true,
	"log_statement": true, "log_statement_sample_rate": true, "log_statement_stats": true,
	"log_temp_files": true, "log_transaction_sample_rate": true, "max_stack_depth": true,
	"output_plugin_libraries": true, "session_preload_libraries": true, "session_replication_role": true,
	"temp_file_limit": true, "track_activities": true, "track_counts": true, "track_functions": true,
	"track_io_timing": true, "track_wal_io_timing": true, "update_process_title": true, "wal_compression": true,
	"wal_consistency_checking": true, "wal_init_zero": true, "wal_recycle": true, "zero_damaged_pages": true,
	"ignore_system_indexes": true, "check_function_bodies": true,
	"extension_control_path": true, "log_lock_failures": true, "track_cost_delay_timing": true,
}

// laterSetting reports whether a SET or RESET names a setting of laterSettings,
// or a name this file cannot read exactly: a U&"..." name, whose escapes may
// spell any setting (the sixth review's B: SET U&"sessionfreplicationfrole"
// was classed a change of the session).
func laterSetting(v view) bool {
	for i, t := range v {
		if t.unicode || (v.name(i) && laterSettings[unquotedName(t)]) {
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
	if strings.EqualFold(name, "search_path") {
		// The value must be a plain string that names no system schema
		// (systemPath): an expression may compute any path.
		if i+5 >= len(tokens) || !isOther(tokens[i+3], ",") || tokens[i+4].kind != tokString ||
			!(isOther(tokens[i+5], ",") || isOther(tokens[i+5], ")")) || systemPathText(tokens[i+4]) {
			return engine.EffectUnknown
		}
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
