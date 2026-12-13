package mariadb

// This file holds the closed grammar of the import's inspection (inspect.go,
// engine.Transfers): the shapes mariadb-dump writes, by which alone a statement
// is plain, and the one-statement rule for a text the client sends whole.
// The shapes are those of the lab's mariadb-dump 11.8.9 and of "INSERT",
// "CREATE TABLE", "CREATE PROCEDURE", "CREATE TRIGGER", "CREATE EVENT" and
// "Programmatic & Compound Statements" of the MariaDB documentation.

// insertShape follows an INSERT or REPLACE token by token, as it is read, also
// past the tokens kept, and tells whether it is mariadb-dump's shape:
// {INSERT [IGNORE] | REPLACE} INTO name[.name] [(name, ...)] VALUES (literal,
// ...)[, (literal, ...) ...], where a literal is a number with or without a
// sign, a string with or without an introducer (_charset, N), a hexadecimal or
// bit value (0x.., X'..', B'..'), NULL, TRUE or FALSE ("Literals").
type insertShape struct {
	step int
	bad  bool
	sign bool
	// intro says that an introducer was read before a string.
	intro bool
}

const (
	myInsIgnore = iota
	myInsName
	myInsAfterName
	myInsQualified
	myInsAfterQualified
	myInsColumn
	myInsColumnNext
	myInsValues
	myInsRowOpen
	myInsLiteral
	myInsLiteralNext
	myInsRowNext
)

// feed reads the next token after INSERT or REPLACE.
func (s *insertShape) feed(t token) {
	if s.bad {
		return
	}
	word := func(w string) bool { return t.kind == tokWord && t.word == w }
	name := t.kind == tokWord || t.kind == tokQuoted
	ok := true
	switch s.step {
	case myInsIgnore:
		switch {
		case word("IGNORE"):
		case word("INTO"):
			s.step = myInsName
		default:
			ok = false
		}
	case myInsName:
		ok, s.step = name, myInsAfterName
	case myInsAfterName, myInsAfterQualified:
		switch {
		case s.step == myInsAfterName && isOther(t, "."):
			s.step = myInsQualified
		case isOther(t, "("):
			s.step = myInsColumn
		case word("VALUES"), word("VALUE"):
			s.step = myInsRowOpen
		default:
			ok = false
		}
	case myInsQualified:
		ok, s.step = name, myInsAfterQualified
	case myInsColumn:
		ok, s.step = name, myInsColumnNext
	case myInsColumnNext:
		switch {
		case isOther(t, ","):
			s.step = myInsColumn
		case isOther(t, ")"):
			s.step = myInsValues
		default:
			ok = false
		}
	case myInsValues:
		ok, s.step = word("VALUES") || word("VALUE"), myInsRowOpen
	case myInsRowOpen:
		ok, s.step = isOther(t, "("), myInsLiteral
	case myInsLiteral:
		switch {
		case s.intro:
			ok, s.intro, s.step = t.kind == tokString, false, myInsLiteralNext
		case s.sign:
			ok, s.sign, s.step = isOther(t, "0"), false, myInsLiteralNext
		case isOther(t, "-") || isOther(t, "+"):
			s.sign = true
		case t.kind == tokWord && (t.word == "N" || len(t.word) > 1 && t.word[0] == '_'):
			s.intro = true
		case t.kind == tokString || isOther(t, "0") || word("NULL") || word("TRUE") || word("FALSE"):
			s.step = myInsLiteralNext
		default:
			ok = false
		}
	case myInsLiteralNext:
		switch {
		case isOther(t, ","):
			s.step = myInsLiteral
		case isOther(t, ")"):
			s.step = myInsRowNext
		default:
			ok = false
		}
	case myInsRowNext:
		ok, s.step = isOther(t, ","), myInsRowOpen
	default:
		ok = false
	}
	if !ok {
		s.bad = true
	}
}

// several reports whether a text holds a semicolon with a token after it, the
// executed comments' markers left out.
func several(text string) bool {
	l := &lexer{s: text, m: mode{backslashes: true}}
	semi := false
	for {
		t, ok := l.next()
		if !ok {
			return false
		}
		if t.kind == tokMarker {
			continue
		}
		if semi {
			return true
		}
		semi = isOther(t, ";")
	}
}

// withoutMarkers returns a text's tokens without the executed comments'
// markers, at most maxBodyTokens of them.
func withoutMarkers(text string) (view, bool) {
	l := &lexer{s: text, m: mode{backslashes: true}}
	var v view
	for {
		t, ok := l.next()
		if !ok {
			return v, true
		}
		if t.kind == tokMarker {
			continue
		}
		if len(v) >= maxBodyTokens {
			return nil, false
		}
		v = append(v, t)
	}
}

// ok reports whether the statement read so far is mariadb-dump's shape, whole.
func (s *insertShape) ok() bool { return !s.bad && s.step == myInsRowNext }

// setvalShape reports whether DO or SELECT SETVAL(name, ...) passes literals
// only after the sequence's name, as mariadb-dump writes it: DO
// SETVAL(`s`, 1001, 0).
func setvalShape(v view) bool {
	i := 3
	if v.other(i+1, ".") {
		i += 2
	}
	for i++; i < len(v)-1; i++ {
		switch {
		case isOther(v[i], ","), isOther(v[i], "0"), isOther(v[i], "-"), v.word(i) == "TRUE", v.word(i) == "FALSE":
		default:
			return false
		}
	}
	return true
}

// plainCalls reports whether a structure statement (a table's, a view's or an
// index's definition) calls no function but those of builtinCalls, so that
// what its defaults, checks, generated columns or query run later, as rows are
// added or the view is read, is known to change nothing beyond the value it
// makes. A call is a name followed by "(" ("Function Calls"), but where the
// name is of the object the statement makes or names (after TABLE, KEY,
// INDEX, REFERENCES, ON, VIEW, CONSTRAINT), or is a type or a key word that
// takes a parenthesis. A built-in function's name is the server's own even
// where a stored function of the same name exists ("Function Name Parsing and
// Resolution": a stored function of a built-in's name is called only
// qualified), so that the names of builtinCalls cannot reach code of the
// database; a qualified name, or a quoted one, is a stored function.
func plainCalls(v view) bool {
	for i := 1; i < len(v); i++ {
		if !v.other(i, "(") {
			continue
		}
		prev := v[i-1]
		if prev.kind != tokWord && prev.kind != tokQuoted {
			continue
		}
		if v.other(i-2, ".") {
			return false
		}
		if callContext[v.word(i-2)] {
			continue
		}
		if prev.kind == tokQuoted {
			return false
		}
		if !keywordParens[prev.word] && !builtinCalls[prev.word] {
			return false
		}
	}
	return true
}

// callContext are the words after which a name followed by "(" is the name of
// an object with its columns.
var callContext = map[string]bool{
	"TABLE": true, "KEY": true, "INDEX": true, "REFERENCES": true, "ON": true, "VIEW": true, "UNIQUE": true,
	"FULLTEXT": true, "SPATIAL": true, "CONSTRAINT": true, "EXISTS": true,
}

// keywordParens are the types that take a length or a list ("Data Types"),
// and the key words a parenthesis follows without a call.
var keywordParens = map[string]bool{
	"INT": true, "INTEGER": true, "TINYINT": true, "SMALLINT": true, "MEDIUMINT": true, "BIGINT": true, "DECIMAL": true,
	"DEC": true, "NUMERIC": true, "FIXED": true, "FLOAT": true, "DOUBLE": true, "REAL": true, "CHAR": true,
	"CHARACTER": true, "VARCHAR": true, "NCHAR": true, "NVARCHAR": true, "BINARY": true, "VARBINARY": true,
	"BIT": true, "ENUM": true, "SET": true, "DATETIME": true, "TIMESTAMP": true, "TIME": true, "YEAR": true,
	"VECTOR": true, "PRECISION": true, "VARYING": true,
	"KEY": true, "INDEX": true, "UNIQUE": true, "CHECK": true, "AS": true, "DEFAULT": true, "IN": true,
	"VALUES": true, "THAN": true, "RANGE": true, "LIST": true, "HASH": true, "COLUMNS": true, "WITH": true,
	"AND": true, "OR": true, "NOT": true, "XOR": true, "WHEN": true, "THEN": true, "ELSE": true, "CASE": true,
	"EXISTS": true, "SELECT": true, "FROM": true, "JOIN": true, "OVER": true, "BY": true, "ANY": true, "ALL": true,
	"SOME": true, "WHERE": true, "BETWEEN": true, "LIKE": true, "IS": true, "DISTINCT": true, "ROW": true,
	"ON": true, "USING": true, "HAVING": true, "UNION": true, "PARTITION": true, "SUBPARTITION": true,
}

// builtinCalls are built-in functions that compute a value from their
// arguments or read the clock, and change nothing ("Built-in Functions"):
// what mariadb-dump writes in the defaults, checks and views of a database.
var builtinCalls = map[string]bool{
	"CURRENT_TIMESTAMP": true, "NOW": true, "CURDATE": true, "CURRENT_DATE": true, "CURTIME": true,
	"CURRENT_TIME": true, "LOCALTIME": true, "LOCALTIMESTAMP": true, "UTC_TIMESTAMP": true, "UTC_DATE": true,
	"SYSDATE": true, "UNIX_TIMESTAMP": true, "UUID": true, "CONCAT": true, "CONCAT_WS": true, "LOWER": true,
	"UPPER": true, "LCASE": true, "UCASE": true, "LENGTH": true, "CHAR_LENGTH": true, "SUBSTRING": true,
	"SUBSTR": true, "TRIM": true, "LTRIM": true, "RTRIM": true, "REPLACE": true, "LEFT": true, "RIGHT": true,
	"ABS": true, "ROUND": true, "TRUNCATE": true, "FLOOR": true, "CEIL": true, "CEILING": true,
	"COALESCE": true, "IFNULL": true, "NULLIF": true, "IF": true, "CAST": true, "CONVERT": true,
	"DATE_FORMAT": true, "DATE": true, "MONTH": true, "DAY": true, "COUNT": true, "SUM": true, "AVG": true,
	"MIN": true, "MAX": true, "GROUP_CONCAT": true, "JSON_OBJECT": true, "JSON_ARRAY": true, "JSON_VALID": true,
	"MD5": true, "SHA1": true, "SHA2": true, "HEX": true, "UNHEX": true, "GREATEST": true, "LEAST": true,
	"MOD": true, "POWER": true, "SQRT": true, "SIGN": true, "LPAD": true, "RPAD": true, "REPEAT": true,
}

// oneStatement reports whether the tokens of a text the client sends whole
// (the executed comments' markers left out), which hold a semicolon with more
// after it, are exactly one statement in which the server reads every
// semicolon: one CREATE PROCEDURE, FUNCTION, TRIGGER or EVENT whose body is a
// compound statement, or one BEGIN NOT ATOMIC block, and nothing after its END
// but its label and a semicolon. The server runs every statement of a text it
// reads (the client's multi-statements are on), so that a second statement in
// one text is one the inspection could read otherwise (as it once did for
// BEGIN as a column's name). PACKAGE is not taken.
func oneStatement(v view) bool {
	body := bodyStart(v)
	if body < 0 {
		return false
	}
	for i := 0; i < body; i++ {
		if v.other(i, ";") {
			return false
		}
	}
	end, ok := walkBody(v, body)
	if !ok {
		return false
	}
	rest := v[end:]
	return len(rest) == 0 || len(rest) == 1 && isOther(rest[0], ";")
}

// compoundOpener reports whether a word opens a compound statement where a
// statement begins.
func compoundOpener(w string) bool {
	switch w {
	case "BEGIN", "IF", "CASE", "LOOP", "WHILE", "REPEAT", "FOR":
		return true
	}
	return false
}

// label reports whether a label stands at i: a name and a colon before BEGIN,
// LOOP, WHILE, REPEAT or FOR ("Labels").
func label(v view, i int) bool {
	if !v.name(i) || !v.other(i+1, ":") {
		return false
	}
	switch v.word(i + 2) {
	case "BEGIN", "LOOP", "WHILE", "REPEAT", "FOR":
		return true
	}
	return false
}

// bodyStart returns where the compound body of a definition starts, or -1.
func bodyStart(v view) int {
	if v.word(0) == "BEGIN" && v.word(1) == "NOT" && v.word(2) == "ATOMIC" {
		return 0
	}
	if v.word(0) != "CREATE" {
		return -1
	}
	h := head(v)
	if h.kind < 0 {
		return -1
	}
	kind := v.word(h.kind)
	i := h.kind + 1
	if v.word(i) == "IF" && v.word(i+1) == "NOT" && v.word(i+2) == "EXISTS" {
		i += 3
	}
	if !v.name(i) {
		return -1
	}
	i++
	if v.other(i, ".") && v.name(i+1) {
		i += 2
	}
	opener := func(i int) int {
		if i < len(v) && (compoundOpener(v.word(i)) || label(v, i)) {
			return i
		}
		return -1
	}
	switch kind {
	case "PROCEDURE", "FUNCTION":
		if !v.other(i, "(") {
			return -1
		}
		depth := 0
		for ; i < len(v); i++ {
			switch {
			case v.other(i, "("):
				depth++
			case v.other(i, ")"):
				depth--
			}
			if depth == 0 {
				break
			}
		}
		// The characteristics up to the body: no semicolon, no opener
		// inside parentheses.
		depth = 0
		for i++; i < len(v); i++ {
			switch {
			case v.other(i, "("):
				depth++
			case v.other(i, ")"):
				depth--
			case v.other(i, ";"):
				return -1
			case depth == 0 && (compoundOpener(v.word(i)) || label(v, i)):
				return i
			}
		}
		return -1
	case "TRIGGER":
		if w := v.word(i); w != "BEFORE" && w != "AFTER" {
			return -1
		}
		switch v.word(i + 1) {
		case "INSERT", "UPDATE", "DELETE":
		default:
			return -1
		}
		i += 2
		if v.word(i) != "ON" || !v.name(i+1) {
			return -1
		}
		i += 2
		if v.other(i, ".") && v.name(i+1) {
			i += 2
		}
		if v.word(i) != "FOR" || v.word(i+1) != "EACH" || v.word(i+2) != "ROW" {
			return -1
		}
		i += 3
		if w := v.word(i); (w == "FOLLOWS" || w == "PRECEDES") && v.name(i+1) {
			i += 2
		}
		return opener(i)
	case "EVENT":
		depth := 0
		for ; i < len(v); i++ {
			switch {
			case v.other(i, "("):
				depth++
			case v.other(i, ")"):
				depth--
			case v.other(i, ";"):
				return -1
			case depth == 0 && v.word(i) == "DO":
				return opener(i + 1)
			}
		}
	}
	return -1
}

// frame is one compound statement open in a body.
type frame struct {
	kind string
	// expr marks a CASE of an expression, which END closes wherever it
	// stands; until, a REPEAT whose UNTIL was read; did, a WHILE or FOR
	// whose DO was read.
	expr, until, did bool
}

// walkBody follows a compound body from its opener at i, as the server's
// grammar reads it ("BEGIN END", "IF", "CASE Statement", "LOOP", "WHILE",
// "REPEAT LOOP", "FOR", "DECLARE HANDLER", "Labels"): a compound statement
// opens only where a statement begins (the body's start, after a semicolon,
// after BEGIN [NOT ATOMIC], THEN or ELSE of an IF or a CASE statement, the DO
// of a WHILE or a FOR, LOOP, REPEAT, a label, the conditions of a handler);
// every END closes the innermost one, with its kind's word after it where it
// has one, and a label. BEGIN or END anywhere else (as a name), a semicolon
// inside parentheses, or more tokens after the body's END refuse. It returns
// the position after the body's END.
func walkBody(v view, i int) (int, bool) {
	var stack []frame
	start, parens, declare := true, 0, false
	top := func() *frame {
		if len(stack) == 0 {
			return nil
		}
		return &stack[len(stack)-1]
	}
	for j := i; j < len(v); j++ {
		t := v[j]
		switch {
		case isOther(t, ";"):
			if parens != 0 || len(stack) == 0 {
				return 0, false
			}
			start, declare = true, false
			continue
		case isOther(t, "("):
			parens++
			start = false
			continue
		case isOther(t, ")"):
			if parens--; parens < 0 {
				return 0, false
			}
			continue
		}
		f := top()
		if start && parens == 0 && label(v, j) {
			j++ // the colon; the opener follows
			continue
		}
		if t.kind != tokWord {
			start = false
			continue
		}
		w := t.word
		atStart := start && parens == 0
		if atStart {
			start = false
			switch w {
			case "BEGIN":
				stack = append(stack, frame{kind: w})
				if v.word(j+1) == "NOT" && v.word(j+2) == "ATOMIC" {
					j += 2
				}
				start = true
				continue
			case "IF", "CASE", "WHILE", "FOR":
				stack = append(stack, frame{kind: w})
				continue
			case "LOOP", "REPEAT":
				stack = append(stack, frame{kind: w})
				start = true
				continue
			case "ELSEIF":
				if f == nil || f.kind != "IF" {
					return 0, false
				}
				continue
			case "ELSE":
				if f == nil || (f.kind != "IF" && (f.kind != "CASE" || f.expr)) {
					return 0, false
				}
				start = true
				continue
			case "WHEN":
				if f == nil || f.kind != "CASE" || f.expr {
					return 0, false
				}
				continue
			case "UNTIL":
				if f == nil || f.kind != "REPEAT" {
					return 0, false
				}
				f.until = true
				continue
			case "DECLARE":
				declare = true
				continue
			case "END":
				// Closes below.
			default:
				continue
			}
		}
		switch w {
		case "CASE":
			stack = append(stack, frame{kind: w, expr: true})
			continue
		case "THEN":
			if parens == 0 && f != nil && !f.expr && (f.kind == "IF" || f.kind == "CASE") {
				start = true
			}
			continue
		case "DO":
			if parens == 0 && f != nil && (f.kind == "WHILE" || f.kind == "FOR") && !f.did {
				f.did, start = true, true
			}
			continue
		case "HANDLER":
			if !declare || v.word(j+1) != "FOR" {
				continue
			}
			k, ok := handlerConditions(v, j+2)
			if !ok {
				return 0, false
			}
			j, start = k-1, true
			continue
		case "BEGIN":
			return 0, false
		case "END":
		default:
			continue
		}
		// END.
		switch {
		case f == nil:
			return 0, false
		case f.expr:
			stack = stack[:len(stack)-1]
			continue
		case !atStart && !(f.kind == "REPEAT" && f.until):
			return 0, false
		}
		stack = stack[:len(stack)-1]
		if f.kind != "BEGIN" {
			if v.word(j+1) != f.kind {
				return 0, false
			}
			j++
		}
		if v.name(j+1) && (j+2 == len(v) || v.other(j+2, ";")) {
			j++
		}
		if len(stack) == 0 {
			return j + 1, true
		}
		if !v.other(j+1, ";") {
			return 0, false
		}
		start = false
	}
	return 0, false
}

// handlerConditions reads the conditions of DECLARE ... HANDLER FOR from i:
// SQLSTATE [VALUE] 'state', SQLWARNING, NOT FOUND, SQLEXCEPTION, an error's
// number or a condition's name, separated by commas ("DECLARE HANDLER"). It
// returns the position of the handler's statement.
func handlerConditions(v view, i int) (int, bool) {
	for {
		switch {
		case v.word(i) == "SQLSTATE":
			i++
			if v.word(i) == "VALUE" {
				i++
			}
			if i >= len(v) || v[i].kind != tokString {
				return 0, false
			}
			i++
		case v.word(i) == "NOT" && v.word(i+1) == "FOUND":
			i += 2
		case v.other(i, "0"), v.name(i):
			i++
		default:
			return 0, false
		}
		if !v.other(i, ",") {
			return i, true
		}
		i++
	}
}
