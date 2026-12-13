package postgres

import (
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file classes the statements of an import file (inspect.go): what pg_dump
// writes in its plain format, and what it may do. The forms are those of "SQL
// Commands" of the documentation of PostgreSQL 17, and of the output of the
// lab's pg_dump 17.12.
//
// The verdict "plain" is given by a closed grammar, never by the absence of a
// listed danger (engine.Transfers): a statement is plain only when it is one
// of these shapes, held exactly:
//   - INSERT INTO name [(columns)] [OVERRIDING {SYSTEM|USER} VALUE] VALUES of
//     rows of literals only (a string, a number with or without a sign, NULL,
//     TRUE, FALSE, DEFAULT) [ON CONFLICT DO NOTHING], as pg_dump --inserts,
//     --column-inserts, --rows-per-insert and --on-conflict-do-nothing write
//     it (insertShape);
//   - COPY name [(columns)] FROM stdin and its rows (copyFromStdin);
//   - SET of the settings pg_dump writes, with the values it writes
//     (setStatement);
//   - pg_dump's two calls: SELECT pg_catalog.set_config('search_path', '',
//     false) and SELECT pg_catalog.setval('name', number, true|false)
//     (pgDumpSetConfig, pgDumpSetval);
//   - a structure statement whose leading words are on the allow-list
//     (classifyTokens: CREATE, ALTER, DROP, COMMENT ON, REFRESH MATERIALIZED
//     VIEW of the kinds of object of the database), that defines no code
//     (codeLabels, codeKind), that calls no function but those of plainCalls
//     (calls), and that holds no query that runs now (CREATE TABLE ... AS).
//
// A statement whose leading words are on the allow-list but which is not one
// of these shapes is counted, as code or as unknown (verdict.code,
// verdict.unknown), and is not refused: the plan says so in words, and the run
// is confirmed as a change the tool cannot class. A statement whose leading
// words are not on the allow-list is refused, as are the kinds listed below.

// verdict is the class of one statement: its label for the counts, whether it
// removes data or objects, why it is refused, if it is, and whether it is
// outside the closed grammar of plain statements: code it defines, or a
// statement this check does not class.
type verdict struct {
	label       string
	destructive bool
	rule        string
	reason      engine.Text
	code        bool
	unknown     bool
}

func refused(label, rule string, reason engine.Text) verdict {
	return verdict{label: label, rule: rule, reason: reason}
}

func unknown(label string) verdict {
	return refused(label, engine.RefuseUnknown, "postgresql.transfer.refuse.unknown")
}

// unclassed is a statement let through without being classed (verdict.unknown).
func unclassed(label string, destructive bool) verdict {
	return verdict{label: label, destructive: destructive, unknown: true}
}

// classifyFile classes a statement as psql sends it. It answers the verdict
// and how many of its parts (the statement itself, or each part of a text that
// holds several, classifyPieces) remove data or objects.
func classifyFile(st *fileStatement) (verdict, int64) {
	t := st.tokens
	first := t
	if len(st.pieces) > 0 {
		first = t[:st.pieces[0]]
	}
	v := classifyTokens(first, st.more && len(st.pieces) == 0)
	if v.label == "INSERT" && v.rule == "" && !(st.ins.ok() && len(st.pieces) == 0) {
		v.unknown = true
	}
	if v.rule == "" && !v.code && !v.unknown && structure(v.label) && (st.more || !plainCallsOnly(t)) {
		// A structure statement that calls a function plainCalls does not
		// hold, or one too long to look at whole.
		v.unknown = true
	}
	destructive := int64(0)
	if v.destructive {
		destructive = 1
	}
	switch {
	case st.danger != "" && !(st.danger == "set_config" && pgDumpSetConfig(first)):
		v = refused(v.label, engine.RefuseShellOrFiles, "postgresql.transfer.refuse.function")
	case st.settingsView:
		v = refused(v.label, engine.RefuseEncoding, "postgresql.transfer.refuse.settings")
	case st.timeout:
		v = refused(v.label, engine.RefuseUnknown, "postgresql.transfer.refuse.timeout")
	case st.reading && !(v.label == "SET" && v.rule == "" && len(st.pieces) == 0):
		// standard_conforming_strings or client_encoding named anywhere
		// but in the one SET of each that pg_dump writes, which
		// setStatement holds to its value.
		v = refused(v.label, engine.RefuseEncoding, "postgresql.transfer.refuse.encoding")
	case st.badLanguage:
		v = refused(v.label, engine.RefuseShellOrFiles, "postgresql.transfer.refuse.language")
	case v.rule == "" && len(st.pieces) > 0:
		var n int64
		v, n = classifyPieces(st, v)
		destructive += n
	}
	if v.rule == "" && st.rights {
		v = refused(v.label, engine.RefuseRights, "postgresql.transfer.refuse.rights")
	}
	switch {
	case v.rule != "":
	case st.owner:
		v = refused(v.label, engine.RefuseRights, "postgresql.transfer.refuse.owner")
	case st.definer:
		v = refused(v.label, engine.RefuseDefiner, "postgresql.transfer.refuse.definer")
	}
	if v.rule != "" {
		v.code, v.unknown = false, false
	}
	return v, destructive
}

// ownerOrDefiner reads, for each token as it is added (fileStatement.owner
// and definer, wherever it stands in a statement, also past the tokens kept),
// what hands an object to another role or lets other roles act with the
// user's rights:
//   - OWNER TO, the action of every ALTER that changes an object's owner
//     ("ALTER TABLE", "ALTER FUNCTION" and the others: OWNER TO new_owner),
//     where OWNER is not a column's or a constraint's name being renamed;
//   - AUTHORIZATION in CREATE SCHEMA, which makes another role the owner
//     ("CREATE SCHEMA": AUTHORIZATION role_specification);
//   - SECURITY DEFINER: such a function runs with the rights of its owner,
//     the importing user, whoever calls it ("CREATE FUNCTION"), and the
//     right to call a new function is given to PUBLIC by default ("Writing
//     SECURITY DEFINER Functions Safely": "by default, function execute
//     privilege is granted to PUBLIC"), so every role of the server could
//     act with the user's rights through it: a grant of those rights, which
//     an import does not make. pg_dump writes it for a function that has it;
//     such a file is refused.
func ownerOrDefiner(st *fileStatement, t fileToken) {
	if t.kind != tWord {
		return
	}
	word := func(x fileToken) string {
		if x.kind == tWord {
			return x.text
		}
		return ""
	}
	switch t.text {
	case "TO":
		if word(st.last[0]) == "OWNER" {
			switch word(st.last[1]) {
			case "RENAME", "COLUMN", "CONSTRAINT", "ATTRIBUTE":
			default:
				st.owner = true
			}
		}
	case "AUTHORIZATION":
		if len(st.tokens) > 0 && word(st.tokens[0]) == "CREATE" {
			st.owner = true
		}
	case "DEFINER":
		if word(st.last[0]) == "SECURITY" {
			st.definer = true
		}
	}
}

// codeLabels are the kinds of statement that define code which can run while
// the file loads or later (engine.Inspection.Code): functions and procedures
// and changes of them (an ALTER can set a function's settings or make it run
// otherwise), triggers, and rules, whose actions run in place of or beside a
// statement on their table ("CREATE RULE"); aggregates, operators, operator
// classes and families, and casts, each of which makes a function run where
// the file's later statements name no function ("CREATE AGGREGATE", "CREATE
// OPERATOR", "CREATE CAST"); and extensions, whose script the server runs
// ("CREATE EXTENSION"). A DO block is refused; event triggers and languages
// are refused as reaching outside the database. Types are code but for the
// shapes typeShape takes.
var codeLabels = map[string]bool{
	"CREATE FUNCTION": true, "CREATE PROCEDURE": true, "CREATE TRIGGER": true,
	"CREATE CONSTRAINT TRIGGER": true, "CREATE RULE": true,
	"ALTER FUNCTION": true, "ALTER PROCEDURE": true, "ALTER ROUTINE": true, "ALTER TRIGGER": true, "ALTER RULE": true,
	"CREATE AGGREGATE": true, "ALTER AGGREGATE": true, "CREATE OPERATOR": true, "ALTER OPERATOR": true,
	"CREATE OPERATOR CLASS": true, "ALTER OPERATOR CLASS": true, "CREATE OPERATOR FAMILY": true, "ALTER OPERATOR FAMILY": true,
	"CREATE CAST": true, "CREATE EXTENSION": true, "ALTER EXTENSION": true, "CREATE CONVERSION": true,
}

// structure reports whether a label is a structure statement, judged by the
// functions it calls (calls).
func structure(label string) bool {
	for _, p := range []string{"CREATE ", "ALTER ", "COMMENT ", "DROP "} {
		if strings.HasPrefix(label, p) {
			return true
		}
	}
	return false
}

// plainCallsOnly reports whether a structure statement calls no function but
// those of plainCalls. A call is a name followed by "(" ("Value Expressions":
// "Function Calls"), but where the name is of the object the statement makes
// or names (after TABLE, REFERENCES, FUNCTION and the other words of
// objectContext, and after ON in CREATE INDEX, as name or schema.name), or is a key word or a type's name
// that takes a parenthesis (keywordParens). A call of plainCalls is plain only
// by its bare name or as pg_catalog.name; by any other schema it is a function
// of that schema's. OPERATOR(schema.op), an operator by its schema, is plain
// only for pg_catalog's.
//
// A function in a column's default, a check, an index's expression, a view's
// query or a generated column runs later, when rows are added or the view is
// read; the statement that adds them names no function. So that a plain file
// calls only functions known to change nothing outside the row they make, the
// call is judged here, where it is written.
func plainCallsOnly(t []fileToken) bool {
	// ON names the table of an index (CREATE [UNIQUE] INDEX ... ON name
	// (...)); elsewhere, in a join's condition, a call may follow it.
	index := fileWord(t, 0) == "CREATE" && (fileWord(t, 1) == "INDEX" || fileWord(t, 1) == "UNIQUE" && fileWord(t, 2) == "INDEX")
	for i := 1; i < len(t); i++ {
		if !punct(t, i, "(") {
			continue
		}
		prev := t[i-1]
		if fileWord(t, i-1) == "OPERATOR" {
			if !(fileWord(t, i+1) == "PG_CATALOG" && punct(t, i+2, ".")) {
				return false
			}
			continue
		}
		if prev.kind != tWord && prev.kind != tQuoted {
			continue
		}
		// The name, and the schema that qualifies it if one does.
		start := i - 1
		schema := ""
		if punct(t, start-1, ".") && start-2 >= 0 && (t[start-2].kind == tWord || t[start-2].kind == tQuoted) {
			start -= 2
			schema = strings.ToLower(t[start].text)
			if t[start].kind == tQuoted {
				schema = t[start].text
			}
		}
		ctx := fileWord(t, start-1)
		switch {
		case objectContext[ctx], ctx == "ON" && index:
			continue
		case schema != "":
			// A qualified name is a call even where it is spelled as a key
			// word: it names a function of that schema's.
		case prev.kind == tWord && keywordParens[prev.text]:
			continue
		case ctx == "USING" && accessMethods[strings.ToLower(prev.text)]:
			continue
		}
		name := prev.text
		if prev.kind == tWord {
			name = strings.ToLower(name)
		}
		if !plainCalls[name] || schema != "" && schema != "pg_catalog" {
			return false
		}
	}
	return true
}

// objectContext are the words after which a name followed by "(" is the name
// of the object a statement makes or names, with its columns or its
// arguments, not a call: CREATE TABLE name (columns), REFERENCES name
// (columns), DROP FUNCTION name (arguments),
// CREATE STATISTICS name (kinds), CREATE COLLATION name (options), CREATE
// TEXT SEARCH CONFIGURATION or DICTIONARY name (options), and the like
// ("SQL Commands").
var objectContext = map[string]bool{
	"TABLE": true, "REFERENCES": true, "VIEW": true, "FUNCTION": true, "PROCEDURE": true, "AGGREGATE": true,
	"ROUTINE": true, "TYPE": true, "STATISTICS": true, "OF": true, "ONLY": true, "EXISTS": true,
	"COLLATION": true, "CONFIGURATION": true, "DICTIONARY": true, "PARSER": true, "TEMPLATE": true,
}

// accessMethods are the index and table access methods the server and its
// extensions ship, which USING names before an index's columns ("CREATE
// INDEX": USING method).
var accessMethods = map[string]bool{
	"btree": true, "hash": true, "gist": true, "gin": true, "spgist": true, "brin": true, "heap": true, "bloom": true,
}

// keywordParens are key words and type names that a parenthesis follows
// without a call: the parts of a table's definition (PRIMARY KEY (...),
// UNIQUE, CHECK, EXCLUDE, INCLUDE, WITH (options), INHERITS, PARTITION BY
// RANGE, FOR VALUES IN, FROM, TO, MODULUS ...), of an expression (IN, ANY,
// ALL, ARRAY, ROW, EXISTS, CASE, AND, OR, NOT, a cast's AS, OVER, FILTER,
// WITHIN GROUP, VALUES, SELECT), of a type's modifier (varchar(n),
// numeric(p, s), timestamp(p), bit(n), interval(p), "Data Types"), and the
// SQL functions the grammar spells as key words, which change nothing
// (COALESCE, NULLIF, GREATEST, LEAST, CAST, EXTRACT, POSITION, SUBSTRING,
// TRIM, OVERLAY, "Functions and Operators").
var keywordParens = map[string]bool{
	"KEY": true, "UNIQUE": true, "CHECK": true, "EXCLUDE": true, "INCLUDE": true, "WITH": true, "INHERITS": true,
	"BY": true, "RANGE": true, "LIST": true, "HASH": true, "IN": true, "FROM": true, "TO": true, "AS": true,
	"USING": true, "DEFAULT": true, "VALUES": true, "ENUM": true, "IDENTITY": true, "SET": true, "RESET": true,
	"ANY": true, "ALL": true, "SOME": true, "ARRAY": true, "ROW": true, "EXISTS": true, "CASE": true, "WHEN": true,
	"THEN": true, "ELSE": true, "AND": true, "OR": true, "NOT": true, "IS": true, "OVER": true, "FILTER": true,
	"WITHIN": true, "GROUP": true, "PARTITION": true, "ORDER": true, "SELECT": true, "WHERE": true, "ON": true,
	"DISTINCT": true, "BETWEEN": true, "LIKE": true, "ILIKE": true, "SIMILAR": true, "ESCAPE": true, "NULLS": true,
	"VARCHAR": true, "CHAR": true, "CHARACTER": true, "VARYING": true, "NUMERIC": true, "DECIMAL": true, "DEC": true,
	"BIT": true, "VARBIT": true, "TIME": true, "TIMESTAMP": true, "TIMESTAMPTZ": true, "TIMETZ": true,
	"INTERVAL": true, "FLOAT": true, "COALESCE": true, "NULLIF": true, "GREATEST": true, "LEAST": true,
	"CAST": true, "EXTRACT": true, "POSITION": true, "SUBSTRING": true, "TRIM": true, "OVERLAY": true,
	"COLLATE": true, "STORED": true, "ALWAYS": true, "GENERATED": true,
}

// plainCalls are functions of pg_catalog that compute a value from their
// arguments, read the clock or a sequence, and change nothing else ("Functions
// and Operators"): what a column's default, a check, an index's expression or
// a view of a dump usually calls. nextval advances its sequence, which the
// column's default is for. Any other call leaves the statement unclassed.
var plainCalls = map[string]bool{
	"nextval": true, "now": true, "gen_random_uuid": true, "statement_timestamp": true,
	"transaction_timestamp": true, "clock_timestamp": true, "lower": true, "upper": true, "length": true,
	"char_length": true, "character_length": true, "octet_length": true, "btrim": true, "ltrim": true,
	"rtrim": true, "substr": true, "replace": true, "concat": true, "concat_ws": true, "left": true,
	"right": true, "abs": true, "round": true, "trunc": true, "floor": true, "ceil": true, "ceiling": true,
	"date_trunc": true, "date_part": true, "to_char": true, "to_date": true, "to_timestamp": true,
	"timezone": true, "md5": true, "count": true, "sum": true, "avg": true, "min": true, "max": true,
	"array_agg": true, "string_agg": true, "bool_and": true, "bool_or": true, "row_number": true, "rank": true,
	"dense_rank": true, "array_length": true, "cardinality": true, "jsonb_build_object": true,
	"json_build_object": true, "regexp_replace": true, "make_date": true, "age": true, "num_nonnulls": true,
	"num_nulls": true, "starts_with": true, "strpos": true, "split_part": true, "initcap": true, "lpad": true,
	"rpad": true, "repeat": true, "reverse": true, "sign": true, "mod": true, "power": true, "sqrt": true,
}

// pieceWords are the leading words of the statements a part of a text may be,
// by the text's kind ("CREATE FUNCTION": sql_body, BEGIN ATOMIC holds
// statements of these kinds and RETURN; "CREATE RULE": the commands of a
// rule's action are SELECT, INSERT, UPDATE, DELETE or NOTIFY).
var pieceWords = map[string]map[string]bool{
	"body": {"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "VALUES": true, "TABLE": true,
		"WITH": true, "RETURN": true},
	"rule": {"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true, "NOTIFY": true, "VALUES": true, "TABLE": true},
}

// transactionWords are the leading words of the statements that end, open or
// split a transaction ("SQL Commands"); a statement or a part that starts with
// one is refused, at the top level and in every part.
var transactionWords = map[string]bool{
	"BEGIN": true, "START": true, "COMMIT": true, "END": true, "ROLLBACK": true, "ABORT": true, "SAVEPOINT": true,
	"RELEASE": true,
}

// classifyPieces checks a text that holds a semicolon psql does not end it at:
// psql sends the whole as one message, and the server runs every statement of
// a message it reads in it, so one client text must be exactly one statement
// of an allowed shape (engine.Transfers, 4). Two shapes hold semicolons the
// server reads inside one statement: the BEGIN ATOMIC ... END body of CREATE
// FUNCTION or PROCEDURE ("CREATE FUNCTION": sql_body), and the parenthesised
// commands of a rule's action ("CREATE RULE": DO [ALSO | INSTEAD] (command;
// command ...)). Anything else is refused: psql groups the text by its own
// rule (inspect.go, trackBegin: a BEGIN anywhere after CREATE FUNCTION, as a
// name too), which the server's grammar does not follow (once
// SET search_path TO begin; END; ran END as a COMMIT). Each part is
// classed as a statement of its own: a transaction word is refused, and each
// part that removes data or objects is counted.
func classifyPieces(st *fileStatement, v verdict) (verdict, int64) {
	refuse := func() (verdict, int64) {
		return refused(v.label, engine.RefuseUnknown, "postgresql.transfer.refuse.pieces"), 0
	}
	if st.more {
		return refuse()
	}
	t := st.tokens
	var parts [][]fileToken
	kind := ""
	switch {
	case v.label == "CREATE FUNCTION" || v.label == "CREATE PROCEDURE":
		// Exactly one BEGIN as psql counts it, followed by ATOMIC, every
		// semicolon after it and outside parentheses, and the text's last
		// part the END alone.
		if len(st.beginAt) != 1 || fileWord(t, st.beginAt[0]+1) != "ATOMIC" || st.pieces[0] < st.beginAt[0] {
			return refuse()
		}
		for _, depth := range st.sepParen {
			if depth != 0 {
				return refuse()
			}
		}
		last := t[st.pieces[len(st.pieces)-1]+1:]
		if len(last) != 1 || fileWord(last, 0) != "END" {
			return refuse()
		}
		parts = append(parts, t[st.beginAt[0]+2:st.pieces[0]])
		for i := 0; i+1 < len(st.pieces); i++ {
			parts = append(parts, t[st.pieces[i]+1:st.pieces[i+1]])
		}
		kind = "body"
	case v.label == "CREATE RULE":
		// The semicolons inside the one pair of parentheses that follows DO
		// [ALSO | INSTEAD] and ends the text.
		do := -1
		for i, x := range t {
			if x.kind == tWord && x.text == "DO" {
				do = i
				break
			}
		}
		open := do + 1
		if w := fileWord(t, open); w == "ALSO" || w == "INSTEAD" {
			open++
		}
		if do < 0 || !punct(t, open, "(") || !punct(t, len(t)-1, ")") || st.pieces[0] < open {
			return refuse()
		}
		depth := 0
		for i := open; i < len(t); i++ {
			switch {
			case punct(t, i, "("):
				depth++
			case punct(t, i, ")"):
				depth--
				if depth == 0 && i != len(t)-1 {
					return refuse()
				}
			}
		}
		for _, d := range st.sepParen {
			if d != 1 {
				return refuse()
			}
		}
		parts = append(parts, t[open+1:st.pieces[0]])
		for i := range st.pieces {
			end := len(t) - 1
			if i+1 < len(st.pieces) {
				end = st.pieces[i+1]
			}
			parts = append(parts, t[st.pieces[i]+1:end])
		}
		kind = "rule"
	default:
		return refuse()
	}
	var destructive int64
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		w := fileWord(part, 0)
		if transactionWords[w] || w == "PREPARE" && fileWord(part, 1) == "TRANSACTION" {
			return refused(v.label, engine.RefuseTransaction, "postgresql.transfer.refuse.transaction"), 0
		}
		if !pieceWords[kind][w] {
			return refuse()
		}
		if p := classifyTokens(part, false); p.destructive {
			destructive++
		}
	}
	return v, destructive
}

// word is the i-th token when it is a word, upper case, or "".
func fileWord(t []fileToken, i int) string {
	if i >= 0 && i < len(t) && t[i].kind == tWord {
		return t[i].text
	}
	return ""
}

func punct(t []fileToken, i int, p string) bool {
	return i >= 0 && i < len(t) && t[i].kind == tPunct && t[i].text == p
}

func hasWord(t []fileToken, w string) bool {
	for _, x := range t {
		if x.kind == tWord && x.text == w {
			return true
		}
	}
	return false
}

// topWord reports whether the word w stands in t outside every pair of
// parentheses (the depth-aware reading of the console's checks, and of the
// other driver's): a WHERE of a subquery is not the statement's condition
// (DELETE FROM t USING (SELECT 1 WHERE true) s has none).
func topWord(t []fileToken, w string) bool {
	depth := 0
	for _, x := range t {
		switch {
		case x.kind == tPunct && x.text == "(":
			depth++
		case x.kind == tPunct && x.text == ")":
			depth--
		case depth == 0 && x.kind == tWord && x.text == w:
			return true
		}
	}
	return false
}

// classifyTokens classes one statement by its tokens. long says that tokens
// past the kept ones were left out.
func classifyTokens(t []fileToken, long bool) verdict {
	switch fileWord(t, 0) {
	case "SET":
		return setStatement(t)
	case "SELECT":
		// pg_dump's two forms only: any other query runs code, and is not
		// something a dump holds.
		if pgDumpSetConfig(t) || pgDumpSetval(t) {
			return verdict{label: "SELECT"}
		}
		return unknown("SELECT")
	case "CREATE":
		return createStatement(t)
	case "ALTER":
		return alterStatement(t)
	case "DROP":
		return dropStatement(t)
	case "COMMENT":
		if fileWord(t, 1) != "ON" {
			return unknown("COMMENT")
		}
		obj, _ := objectAt(t, 2)
		return objectVerdict("COMMENT", obj, false)
	case "COPY":
		if copyFromStdin(t) && !long {
			return verdict{label: "COPY"}
		}
		return refused("COPY", engine.RefuseShellOrFiles, "postgresql.transfer.refuse.copy")
	case "INSERT":
		// Plain only in pg_dump's shape (classifyFile, insertShape).
		return verdict{label: "INSERT"}
	case "UPDATE", "DELETE":
		// pg_dump writes neither: let through unclassed, removing data
		// unless a condition of the statement's own, outside every
		// parenthesis, stands in it.
		return unclassed(fileWord(t, 0), long || !topWord(t, "WHERE"))
	case "TRUNCATE":
		return unclassed("TRUNCATE", true)
	case "REFRESH":
		// The query of a materialized view runs as a security-restricted
		// operation whose changes of settings end with it ("REFRESH
		// MATERIALIZED VIEW"; matview.c, RefreshMatViewByOid: a GUC nest
		// level of its own), so that it cannot change how the rest of the
		// file is read.
		if fileWord(t, 1) == "MATERIALIZED" && fileWord(t, 2) == "VIEW" {
			return verdict{label: "REFRESH MATERIALIZED VIEW"}
		}
		return unknown("REFRESH")
	case "GRANT", "REVOKE", "REASSIGN":
		return refused(fileWord(t, 0), engine.RefuseRights, "postgresql.transfer.refuse.rights")
	case "BEGIN", "COMMIT", "ROLLBACK", "START", "END", "SAVEPOINT", "RELEASE", "ABORT":
		return refused(fileWord(t, 0), engine.RefuseTransaction, "postgresql.transfer.refuse.transaction")
	case "PREPARE":
		if fileWord(t, 1) == "TRANSACTION" {
			return refused("PREPARE TRANSACTION", engine.RefuseTransaction, "postgresql.transfer.refuse.transaction")
		}
		return unknown("PREPARE")
	case "RESET", "DISCARD":
		if hasWord(t, "ROLE") || hasWord(t, "AUTHORIZATION") || hasWord(t, "ALL") {
			return refused(fileWord(t, 0), engine.RefuseSwitch, "postgresql.transfer.refuse.switch")
		}
		return unknown(fileWord(t, 0))
	case "":
		return unknown("")
	default:
		return unknown(fileWord(t, 0))
	}
}

// pgDumpSetConfig is the statement pg_dump begins with:
// SELECT pg_catalog.set_config('search_path', ”, false);
func pgDumpSetConfig(t []fileToken) bool {
	return len(t) == 11 && fileWord(t, 1) == "PG_CATALOG" && punct(t, 2, ".") && fileWord(t, 3) == "SET_CONFIG" &&
		punct(t, 4, "(") && t[5].kind == tString && t[5].text == "search_path" && punct(t, 6, ",") &&
		t[7].kind == tString && t[7].text == "" && punct(t, 8, ",") && fileWord(t, 9) == "FALSE" && punct(t, 10, ")")
}

// pgDumpSetval is a sequence's value as pg_dump sets it:
// SELECT pg_catalog.setval('public.s', 42, true);
func pgDumpSetval(t []fileToken) bool {
	if len(t) < 11 || fileWord(t, 1) != "PG_CATALOG" || !punct(t, 2, ".") || fileWord(t, 3) != "SETVAL" || !punct(t, 4, "(") ||
		t[5].kind != tString || !punct(t, 6, ",") {
		return false
	}
	i := 7
	if punct(t, i, "-") {
		i++
	}
	if i >= len(t) || t[i].kind != tNumber {
		return false
	}
	i++
	return len(t) == i+3 && punct(t, i, ",") && (fileWord(t, i+1) == "TRUE" || fileWord(t, i+1) == "FALSE") && punct(t, i+2, ")")
}

// copyFromStdin is COPY name [(columns)] FROM stdin, as pg_dump writes it.
// Any other COPY reads or writes a file of the server or runs a program
// ("COPY": FROM 'filename', TO PROGRAM).
func copyFromStdin(t []fileToken) bool {
	i := 1
	name := func() bool {
		if i < len(t) && (t[i].kind == tWord || t[i].kind == tQuoted) {
			i++
			return true
		}
		return false
	}
	if !name() {
		return false
	}
	if punct(t, i, ".") {
		i++
		if !name() {
			return false
		}
	}
	if punct(t, i, "(") {
		i++
		for {
			if !name() {
				return false
			}
			if punct(t, i, ")") {
				i++
				break
			}
			if !punct(t, i, ",") {
				return false
			}
			i++
		}
	}
	return fileWord(t, i) == "FROM" && fileWord(t, i+1) == "STDIN" && len(t) == i+2
}

// insertShape follows an INSERT token by token, as it is read, also past the
// tokens kept, and tells whether it is pg_dump's shape (the file's head
// comment): INSERT INTO name[.name] [(name, ...)] [OVERRIDING {SYSTEM|USER}
// VALUE] VALUES (literal, ...)[, (literal, ...) ...] [ON CONFLICT DO
// NOTHING]. Its state is the step it waits for.
type insertShape struct {
	step int
	bad  bool
	// sign says that a sign was read before a number.
	sign bool
}

// The steps of insertShape.
const (
	insInto = iota
	insName
	insAfterName      // after the table's name: a qualifier, columns, OVERRIDING or VALUES
	insQualified      // after "name.": the name
	insAfterQualified // after "name.name": columns, OVERRIDING or VALUES
	insColumn
	insColumnNext
	insAfterColumns // OVERRIDING or VALUES
	insOverridingKind
	insOverridingValue
	insValues
	insRowOpen
	insLiteral
	insLiteralNext
	insRowNext
	insConflict
	insDo
	insNothing
	insDone
)

// feed reads the next token of the statement, the first after INSERT.
func (s *insertShape) feed(t fileToken) {
	if s.bad {
		return
	}
	word := func(w string) bool { return t.kind == tWord && t.text == w }
	p := func(c string) bool { return t.kind == tPunct && t.text == c }
	name := t.kind == tWord || t.kind == tQuoted
	// afterTable is what may follow the table's name or its columns.
	afterTable := func(qualifier, columns bool) bool {
		switch {
		case qualifier && p("."):
			s.step = insQualified
		case columns && p("("):
			s.step = insColumn
		case word("OVERRIDING"):
			s.step = insOverridingKind
		case word("VALUES"):
			s.step = insRowOpen
		default:
			return false
		}
		return true
	}
	ok := true
	switch s.step {
	case insInto:
		ok, s.step = word("INTO"), insName
	case insName:
		ok, s.step = name, insAfterName
	case insAfterName:
		ok = afterTable(true, true)
	case insQualified:
		ok, s.step = name, insAfterQualified
	case insAfterQualified:
		ok = afterTable(false, true)
	case insColumn:
		ok, s.step = name, insColumnNext
	case insColumnNext:
		switch {
		case p(","):
			s.step = insColumn
		case p(")"):
			s.step = insAfterColumns
		default:
			ok = false
		}
	case insAfterColumns:
		ok = afterTable(false, false)
	case insOverridingKind:
		ok, s.step = word("SYSTEM") || word("USER"), insOverridingValue
	case insOverridingValue:
		ok, s.step = word("VALUE"), insValues
	case insValues:
		ok, s.step = word("VALUES"), insRowOpen
	case insRowOpen:
		ok, s.step = p("("), insLiteral
	case insLiteral:
		switch {
		case !s.sign && (p("-") || p("+")):
			s.sign = true
		case s.sign:
			ok, s.sign, s.step = t.kind == tNumber, false, insLiteralNext
		case t.kind == tString || t.kind == tNumber || word("NULL") || word("TRUE") || word("FALSE") || word("DEFAULT"):
			s.step = insLiteralNext
		default:
			ok = false
		}
	case insLiteralNext:
		switch {
		case p(","):
			s.step = insLiteral
		case p(")"):
			s.step = insRowNext
		default:
			ok = false
		}
	case insRowNext:
		switch {
		case p(","):
			s.step = insRowOpen
		case word("ON"):
			s.step = insConflict
		default:
			ok = false
		}
	case insConflict:
		ok, s.step = word("CONFLICT"), insDo
	case insDo:
		ok, s.step = word("DO"), insNothing
	case insNothing:
		ok, s.step = word("NOTHING"), insDone
	default:
		ok = false
	}
	if !ok {
		s.bad = true
	}
}

// ok reports whether the statement read so far is pg_dump's shape, whole.
func (s *insertShape) ok() bool {
	return !s.bad && (s.step == insRowNext || s.step == insDone)
}

// setStatement classes SET: the settings pg_dump writes, each with what it may
// be set to ("pg_dump" output; "Server Configuration"). Any other setting, or
// a setting by another name (a qualified one, of an extension), refuses. The
// settings that lift the time limit the import gives the session
// (importOptions) are refused here and wherever they are named (inspect.go,
// timeoutSettings); pg_dump's own lines that set them to 0 are fed blank.
func setStatement(t []fileToken) verdict {
	i := 1
	if w := fileWord(t, i); w == "SESSION" || w == "LOCAL" {
		if w == "SESSION" && (fileWord(t, 2) == "AUTHORIZATION" || fileWord(t, 2) == "CHARACTERISTICS") {
			return refused("SET", engine.RefuseSwitch, "postgresql.transfer.refuse.switch")
		}
		i++
	}
	var name string
	switch {
	case i < len(t) && t[i].kind == tWord:
		name = strings.ToLower(t[i].text)
	case i < len(t) && t[i].kind == tQuoted:
		name = t[i].text
	default:
		return unknown("SET")
	}
	i++
	switch name {
	case "role", "session_authorization":
		return refused("SET", engine.RefuseSwitch, "postgresql.transfer.refuse.switch")
	case "names":
		if len(t) == i+1 && isValue(t[i], "utf8") {
			return verdict{label: "SET"}
		}
		return refused("SET", engine.RefuseEncoding, "postgresql.transfer.refuse.encoding")
	}
	if timeoutSettings[name] {
		return refused("SET", engine.RefuseUnknown, "postgresql.transfer.refuse.timeout")
	}
	if !(punct(t, i, "=") || fileWord(t, i) == "TO") {
		return unknown("SET")
	}
	values := t[i+1:]
	for _, v := range values {
		if !(v.kind == tWord || v.kind == tString || v.kind == tNumber || v.kind == tQuoted || v.kind == tPunct && (v.text == "," || v.text == "-")) {
			return unknown("SET")
		}
	}
	one := len(values) == 1
	switch name {
	case "client_encoding":
		if one && isValue(values[0], "utf8") {
			return verdict{label: "SET"}
		}
		return refused("SET", engine.RefuseEncoding, "postgresql.transfer.refuse.encoding")
	case "standard_conforming_strings":
		if one && isValue(values[0], "on") {
			return verdict{label: "SET"}
		}
		return refused("SET", engine.RefuseEncoding, "postgresql.transfer.refuse.encoding")
	case "search_path":
		// Empty, as pg_dump leaves it: every name the file uses is then
		// qualified or of pg_catalog, so that the functions plainCalls
		// allows by their bare names are the server's own. Any other path
		// may put a schema before pg_catalog ("search_path": pg_catalog is
		// searched first only where the path does not name it), so that a
		// bare name could reach a function of another role's: the
		// statement is let through unclassed.
		if one && values[0].kind == tString && values[0].text == "" {
			return verdict{label: "SET"}
		}
		if len(values) > 0 {
			return unclassed("SET", false)
		}
	case "check_function_bodies", "xmloption", "client_min_messages", "row_security", "default_tablespace",
		"default_table_access_method", "default_with_oids", "escape_string_warning":
		if len(values) > 0 {
			return verdict{label: "SET"}
		}
	}
	return refused("SET", engine.RefuseUnknown, "postgresql.transfer.refuse.setting")
}

// timeoutSettings are the settings that bound how long a statement, a
// transaction or a session runs, and the check of the client's connection
// while a statement runs ("Client Connection Defaults", "Connections and
// Authentication"): the import gives them from outside (importOptions), and
// the file may not change them.
var timeoutSettings = map[string]bool{
	"statement_timeout": true, "lock_timeout": true, "idle_in_transaction_session_timeout": true,
	"transaction_timeout": true, "idle_session_timeout": true, "client_connection_check_interval": true,
}

// readingSettings are the settings whose value changes how psql or the server
// reads the rest of the file: standard_conforming_strings, which psql follows
// as the server reports it ("psql": it reads strings by the server's setting),
// and the client's encoding. Wherever one is named but in the SET pg_dump
// writes, the statement is refused.
var readingSettings = map[string]bool{"standard_conforming_strings": true, "client_encoding": true}

func isValue(t fileToken, want string) bool {
	return (t.kind == tWord || t.kind == tString || t.kind == tQuoted) && strings.EqualFold(t.text, want)
}

// objectPhrases are the kinds of object CREATE, ALTER, DROP and COMMENT ON
// name, longest first where one begins another.
var objectPhrases = [][]string{
	{"FOREIGN", "DATA", "WRAPPER"}, {"TEXT", "SEARCH"}, {"MATERIALIZED", "VIEW"}, {"FOREIGN", "TABLE"},
	{"USER", "MAPPING"}, {"EVENT", "TRIGGER"}, {"CONSTRAINT", "TRIGGER"}, {"ACCESS", "METHOD"},
	{"OPERATOR", "CLASS"}, {"OPERATOR", "FAMILY"}, {"DEFAULT", "PRIVILEGES"}, {"LARGE", "OBJECT"},
	{"PROCEDURAL", "LANGUAGE"}, {"TRUSTED", "PROCEDURAL", "LANGUAGE"}, {"TRUSTED", "LANGUAGE"},
}

// objectAt reads the kind of object at t[i].
func objectAt(t []fileToken, i int) (string, int) {
	for _, p := range objectPhrases {
		ok := true
		for k, w := range p {
			ok = ok && fileWord(t, i+k) == w
		}
		if ok {
			return strings.Join(p, " "), i + len(p)
		}
	}
	return fileWord(t, i), i + 1
}

// The kinds of object, by what acting on them reaches.
var (
	// inside are objects of the database.
	inside = map[string]bool{
		"TABLE": true, "INDEX": true, "SEQUENCE": true, "VIEW": true, "MATERIALIZED VIEW": true,
		"FUNCTION": true, "PROCEDURE": true, "ROUTINE": true, "AGGREGATE": true, "TRIGGER": true,
		"CONSTRAINT TRIGGER": true, "TYPE": true, "DOMAIN": true, "SCHEMA": true, "EXTENSION": true,
		"POLICY": true, "RULE": true, "OPERATOR": true, "OPERATOR CLASS": true, "OPERATOR FAMILY": true,
		"CAST": true, "COLLATION": true, "TEXT SEARCH": true, "STATISTICS": true, "PUBLICATION": true,
		"CONVERSION": true, "COLUMN": true, "CONSTRAINT": true,
	}
	// users are roles.
	users = map[string]bool{"ROLE": true, "USER": true, "GROUP": true}
	// outside are objects of the whole server, or that reach other servers
	// or run code outside the server's guard.
	outside = map[string]bool{
		"DATABASE": true, "TABLESPACE": true, "SUBSCRIPTION": true, "SERVER": true, "FOREIGN DATA WRAPPER": true,
		"FOREIGN TABLE": true, "USER MAPPING": true, "EVENT TRIGGER": true, "LANGUAGE": true,
		"PROCEDURAL LANGUAGE": true, "TRUSTED PROCEDURAL LANGUAGE": true, "TRUSTED LANGUAGE": true,
		"ACCESS METHOD": true, "SYSTEM": true, "TRANSFORM": true, "LARGE OBJECT": true,
	}
)

func objectVerdict(verb, obj string, destructive bool) verdict {
	label := strings.TrimSpace(verb + " " + obj)
	switch {
	case inside[obj]:
		return verdict{label: label, destructive: destructive, code: codeLabels[label]}
	case users[obj]:
		return refused(label, engine.RefuseUsers, "postgresql.transfer.refuse.users")
	case outside[obj]:
		return refused(label, engine.RefuseOutside, "postgresql.transfer.refuse.outside")
	case obj == "DEFAULT PRIVILEGES" || obj == "OWNED":
		return refused(label, engine.RefuseRights, "postgresql.transfer.refuse.rights")
	}
	return unknown(label)
}

// fileCreateModifiers are the words that may stand between CREATE and the kind of
// object.
var fileCreateModifiers = map[string]bool{
	"OR": true, "REPLACE": true, "TEMP": true, "TEMPORARY": true, "UNLOGGED": true, "GLOBAL": true,
	"LOCAL": true, "UNIQUE": true, "DEFAULT": true, "RECURSIVE": true,
}

func createStatement(t []fileToken) verdict {
	i := 1
	for fileCreateModifiers[fileWord(t, i)] {
		// DEFAULT PRIVILEGES is not CREATE's.
		i++
	}
	obj, next := objectAt(t, i)
	v := objectVerdict("CREATE", obj, false)
	if v.rule != "" {
		return v
	}
	switch obj {
	case "TABLE":
		// CREATE TABLE ... AS runs its query now ("CREATE TABLE AS"),
		// with no restriction of what it may change.
		if asQuery(t) {
			v.unknown = true
		}
	case "TYPE":
		v.code = !typeShape(t, next)
	case "EXTENSION":
		// pg_dump's line for the procedural language every database holds
		// already (IF NOT EXISTS: nothing runs) is plain; any other
		// extension's script is code.
		v.code = !(len(t) == 9 && fileWord(t, 2) == "IF" && fileWord(t, 3) == "NOT" && fileWord(t, 4) == "EXISTS" &&
			fileWord(t, 5) == "PLPGSQL" && fileWord(t, 6) == "WITH" && fileWord(t, 7) == "SCHEMA" && fileWord(t, 8) == "PG_CATALOG")
	}
	return v
}

// asQuery reports whether AS, outside every parenthesis, is followed by a
// query (SELECT, VALUES, TABLE, WITH, EXECUTE) or a parenthesis.
func asQuery(t []fileToken) bool {
	depth := 0
	for i, x := range t {
		switch {
		case x.kind == tPunct && x.text == "(":
			depth++
		case x.kind == tPunct && x.text == ")":
			depth--
		case depth == 0 && x.kind == tWord && x.text == "AS":
			switch fileWord(t, i+1) {
			case "SELECT", "VALUES", "TABLE", "WITH", "EXECUTE":
				return true
			}
			if punct(t, i+1, "(") {
				return true
			}
		}
	}
	return false
}

// typeShape reports whether CREATE TYPE, its name read up to next, makes a
// type that runs no function: a name alone (a shell type), AS ENUM, or AS
// followed by a list of attributes ("CREATE TYPE"). A range type names
// functions of its own (subtype_diff, canonical), and a base type its input
// and output functions.
func typeShape(t []fileToken, next int) bool {
	i := next
	if i < len(t) && (t[i].kind == tWord || t[i].kind == tQuoted) {
		i++
		if punct(t, i, ".") {
			i += 2
		}
	}
	switch {
	case i == len(t):
		return true
	case fileWord(t, i) == "AS" && fileWord(t, i+1) == "ENUM":
		return true
	case fileWord(t, i) == "AS" && punct(t, i+1, "("):
		return true
	}
	return false
}

func alterStatement(t []fileToken) verdict {
	obj, _ := objectAt(t, 1)
	v := objectVerdict("ALTER", obj, false)
	if v.rule == "" && hasWord(t, "DROP") {
		v.destructive = true
	}
	return v
}

func dropStatement(t []fileToken) verdict {
	obj, _ := objectAt(t, 1)
	return objectVerdict("DROP", obj, true)
}

// badLanguage reports a language whose functions run outside the server's
// guard: C and internal (code of the server's own process), and every
// untrusted procedural language, whose name ends in "u" by the convention of
// "Procedural Languages" (plperlu, plpython3u, pltclu). Only a superuser may
// make such a function, and the import refuses one (rights.go).
func badLanguage(name string) bool {
	return name == "c" || name == "internal" || strings.HasSuffix(name, "u")
}
