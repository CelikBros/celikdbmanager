package mariadb

import (
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file reads SQL text only as far as two questions need: where one
// statement ends, and what kind of statement it is. It follows the engine's
// lexical rules: "Comment Syntax", "String Literals", "Identifier Names" and
// "SQL_MODE" (MariaDB), "Comments", "String Literals", "Schema Object Names"
// and "Server SQL Modes" (MySQL). It is not a parser, and it is written to fail
// in one direction: whatever it does not recognise is classed as unknown, and an
// unknown statement is asked about like a destructive one.
//
// What differs from other engines, and is followed here:
//   - Names are quoted with backticks; a double quote quotes a name only under
//     the ANSI_QUOTES mode and a string otherwise.
//   - A backslash escapes the next character inside both kinds of string unless
//     the NO_BACKSLASH_ESCAPES mode is set. A quote may also be written twice.
//   - "#" starts a comment to the end of the line; "--" does only when white
//     space or a control character follows it ("2--1" is a subtraction).
//   - Block comments do not nest (checked on the lab's MariaDB 11.8).
//   - /*! ... */ and /*M! ... */, with or without a version number after the
//     "!", are not comments: the server runs what is inside. Their content is
//     read as code; a plain comment inside one ends at its own "*/" and the
//     next "*/" closes the executed part (checked on the lab's MariaDB 11.8).
//     Where the server would skip the content because of its version number,
//     it is still read as code, which can only make the check ask more.
//   - There are no dollar-quoted strings.
//   - The bodies of routines, triggers and events, and compound statements
//     (BEGIN NOT ATOMIC ... END, IF ... END IF, CASE, LOOP, WHILE, REPEAT,
//     FOR), hold semicolons that do not end the statement.
//
// DELIMITER is a command of the engine's command-line client, not of the
// server. The console understands it the way that client does, so that a
// script written for the client splits the same way here: a line whose first
// word, where no statement has begun, is DELIMITER sets the text that ends
// statements from then on, and is itself never sent. While the delimiter is
// not ";", a semicolon ends nothing, exactly as in that client.
//
// Under the ORACLE mode (MariaDB) the engine reads a different language. The
// split still follows the rules above, and every statement is classed unknown.

// mode is what the connection's sql_mode changes about reading a statement.
type mode struct {
	backslashes bool // a backslash escapes inside a string
	ansiQuotes  bool // a double quote quotes a name
	oracle      bool
}

// modeOf reads the value of @@sql_mode, a list of names separated by commas.
func modeOf(sqlMode string) mode {
	m := mode{backslashes: true}
	for _, name := range strings.Split(strings.ToUpper(sqlMode), ",") {
		switch strings.TrimSpace(name) {
		case "NO_BACKSLASH_ESCAPES":
			m.backslashes = false
		case "ANSI_QUOTES", "ANSI":
			m.ansiQuotes = true
		case "ORACLE":
			m.oracle = true
		}
	}
	return m
}

type tokenKind int

const (
	tokWord tokenKind = iota + 1
	tokString
	tokQuoted
	tokOther
	// tokMarker is the opening "/*!" (with its version) or the closing "*/"
	// of an executed comment. It belongs to the statement's text and means
	// nothing to the classes.
	tokMarker
)

type token struct {
	kind tokenKind
	// word is the upper-case text of a tokWord, the character of a tokOther.
	word       string
	start, end int
}

func isWordStart(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isWordPart(c byte) bool {
	return isWordStart(c) || (c >= '0' && c <= '9')
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// lexer reads a script token by token.
type lexer struct {
	s    string
	i    int
	m    mode
	exec int // how many executed comments are open
}

// skip passes over white space and comments.
func (l *lexer) skip() {
	s, n := l.s, len(l.s)
	for l.i < n {
		c := s[l.i]
		switch {
		case isSpace(c):
			l.i++
		case c == '#':
			for l.i < n && s[l.i] != '\n' {
				l.i++
			}
		case c == '-' && l.i+1 < n && s[l.i+1] == '-' && (l.i+2 == n || s[l.i+2] <= ' '):
			for l.i < n && s[l.i] != '\n' {
				l.i++
			}
		case c == '/' && l.i+1 < n && s[l.i+1] == '*' && !l.execOpener():
			// A plain comment ends at the first "*/".
			if k := strings.Index(s[l.i+2:], "*/"); k >= 0 {
				l.i += 2 + k + 2
			} else {
				l.i = n
			}
		default:
			return
		}
	}
}

// execOpener reports whether an executed comment starts at the position.
func (l *lexer) execOpener() bool {
	rest := l.s[l.i:]
	return strings.HasPrefix(rest, "/*!") || strings.HasPrefix(rest, "/*M!")
}

// next returns the token at the position, after white space and comments.
func (l *lexer) next() (token, bool) {
	l.skip()
	s, n := l.s, len(l.s)
	if l.i >= n {
		return token{}, false
	}
	start := l.i
	c := s[l.i]
	str := func(quote byte, escapes bool) int {
		j := l.i + 1
		for j < n {
			switch {
			case escapes && s[j] == '\\':
				j += 2
			case s[j] == quote:
				if j+1 < n && s[j+1] == quote {
					j += 2
				} else {
					return j + 1
				}
			default:
				j++
			}
		}
		return n
	}
	var t token
	switch {
	case c == '/' && l.execOpener():
		j := l.i + 3
		if s[l.i+2] == 'M' {
			j++
		}
		for j < n && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		l.exec++
		t = token{kind: tokMarker, start: start, end: j}
	case c == '*' && l.exec > 0 && l.i+1 < n && s[l.i+1] == '/':
		l.exec--
		t = token{kind: tokMarker, start: start, end: l.i + 2}
	case c == '\'':
		t = token{kind: tokString, start: start, end: str('\'', l.m.backslashes)}
	case c == '"' && l.m.ansiQuotes:
		t = token{kind: tokQuoted, start: start, end: str('"', false)}
	case c == '"':
		t = token{kind: tokString, start: start, end: str('"', l.m.backslashes)}
	case c == '`':
		t = token{kind: tokQuoted, start: start, end: str('`', false)}
	case isWordStart(c):
		j := l.i + 1
		for j < n && isWordPart(s[j]) {
			j++
		}
		t = token{kind: tokWord, word: strings.ToUpper(s[l.i:j]), start: start, end: j}
	case c >= '0' && c <= '9':
		j := l.i + 1
		for j < n && (isWordPart(s[j]) || s[j] == '.') {
			j++
		}
		t = token{kind: tokOther, word: "0", start: start, end: j}
	default:
		t = token{kind: tokOther, word: string(c), start: start, end: l.i + 1}
	}
	l.i = t.end
	return t, true
}

// split cuts a script into statements.
func split(script string, m mode) []engine.Statement {
	l := &lexer{s: script, m: m}
	delimiter := ";"
	var out []engine.Statement
	var current []token
	flush := func() {
		if len(current) > 0 {
			start, end := current[0].start, current[len(current)-1].end
			out = append(out, engine.Statement{Text: script[start:end], Offset: start, Effect: classify(current, m)})
		}
		current = nil
	}
	parens := 0
	for {
		l.skip()
		if l.i >= len(script) {
			break
		}
		if delimiter != ";" && l.exec == 0 && strings.HasPrefix(script[l.i:], delimiter) {
			l.i += len(delimiter)
			flush()
			parens = 0
			continue
		}
		t, ok := l.next()
		if !ok {
			break
		}
		if len(current) == 0 && t.kind == tokWord && t.word == "DELIMITER" {
			// The client's command: the rest of the line names the new
			// delimiter, its first run of characters without white space.
			end := strings.IndexByte(script[t.end:], '\n')
			if end < 0 {
				end = len(script)
			} else {
				end += t.end
			}
			if fields := strings.Fields(script[t.end:end]); len(fields) > 0 {
				delimiter = fields[0]
			}
			l.i = end
			continue
		}
		if t.kind == tokOther {
			switch t.word {
			case "(":
				parens++
			case ")":
				if parens > 0 {
					parens--
				}
			case ";":
				if delimiter == ";" && parens == 0 && l.exec == 0 && blockDepth(current) == 0 {
					flush()
					continue
				}
			}
		}
		current = append(current, t)
	}
	flush()
	return out
}

// startsStatement reports whether the token before a word puts the word where a
// statement of a compound body may begin.
func startsStatement(tokens []token, i int, closingParen bool) bool {
	if i == 0 {
		return true
	}
	prev := tokens[i-1]
	switch prev.kind {
	case tokOther:
		return prev.word == ";" || prev.word == ":" || (closingParen && prev.word == ")")
	case tokWord:
		switch prev.word {
		case "BEGIN", "THEN", "ELSE", "DO", "LOOP", "REPEAT", "ATOMIC":
			return true
		case "ROW": // FOR EACH ROW, the body of a trigger
			return closingParen
		}
	}
	return false
}

// blockDepth counts the compound blocks still open at the end of the tokens.
func blockDepth(tokens []token) int {
	depth := 0
	word := func(i int) string {
		if i >= 0 && i < len(tokens) && tokens[i].kind == tokWord {
			return tokens[i].word
		}
		return ""
	}
	other := func(i int) string {
		if i >= 0 && i < len(tokens) && tokens[i].kind == tokOther {
			return tokens[i].word
		}
		return ""
	}
	first := 0
	for first < len(tokens) && tokens[first].kind == tokMarker {
		first++
	}
	for i, t := range tokens {
		if t.kind != tokWord {
			continue
		}
		afterEnd := word(i-1) == "END"
		switch t.word {
		case "BEGIN":
			switch {
			case i == first:
				// BEGIN alone opens a transaction; BEGIN NOT ATOMIC opens
				// a compound statement ("BEGIN END", MariaDB).
				if word(i+1) == "NOT" && word(i+2) == "ATOMIC" {
					depth++
				}
			case word(i-1) == "XA":
			default:
				depth++
			}
		case "CASE":
			if !afterEnd {
				depth++
			}
		case "LOOP", "WHILE":
			if !afterEnd {
				depth++
			}
		case "REPEAT":
			// REPEAT( is the string function.
			if !afterEnd && other(i+1) != "(" {
				depth++
			}
		case "IF":
			// IF(a, b, c) is the function; IF EXISTS and END IF open
			// nothing. The statement IF stands where a statement begins.
			if !afterEnd && startsStatement(tokens, i, true) && !ifFunction(tokens, i) {
				depth++
			}
		case "FOR":
			if !afterEnd && startsStatement(tokens, i, false) {
				depth++
			}
		case "END":
			if depth > 0 {
				depth--
			}
		}
	}
	return depth
}

// ifFunction reports whether the IF at i is the function: its parentheses hold
// commas at their own level.
func ifFunction(tokens []token, i int) bool {
	if i+1 >= len(tokens) || tokens[i+1].kind != tokOther || tokens[i+1].word != "(" {
		return false
	}
	depth := 0
	for _, t := range tokens[i+1:] {
		if t.kind != tokOther {
			continue
		}
		switch t.word {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return false
			}
		case ",":
			if depth == 1 {
				return true
			}
		}
	}
	return false
}

// classify says what one statement does, from its words. See the top of the
// file: doubt is always EffectUnknown.
func classify(all []token, m mode) engine.Effect {
	if m.oracle {
		return engine.EffectUnknown
	}
	tokens := make([]token, 0, len(all))
	for _, t := range all {
		if t.kind != tokMarker {
			tokens = append(tokens, t)
		}
	}
	if len(tokens) == 0 || tokens[0].kind != tokWord {
		return engine.EffectUnknown
	}
	scan := func(topOnly bool, words ...string) bool {
		depth := 0
		for _, t := range tokens {
			if t.kind == tokOther {
				if t.word == "(" {
					depth++
				} else if t.word == ")" && depth > 0 {
					depth--
				}
				continue
			}
			if t.kind != tokWord || (topOnly && depth > 0) {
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
	has := func(words ...string) bool { return scan(false, words...) }
	top := func(words ...string) bool { return scan(true, words...) }
	second := ""
	if len(tokens) > 1 && tokens[1].kind == tokWord {
		second = tokens[1].word
	}
	semicolons := false
	for _, t := range tokens {
		semicolons = semicolons || (t.kind == tokOther && t.word == ";")
	}

	first := tokens[0].word
	if semicolons && first != "CREATE" {
		// More than one statement in one text: a compound statement that
		// runs at once, or a script cut where the server would not cut it.
		return engine.EffectUnknown
	}
	switch first {
	case "SELECT", "VALUES", "TABLE", "WITH":
		// A query may change rows in a part of its own (MySQL: WITH ...
		// DELETE); telling which rows would take a parser.
		if first == "WITH" && has("INSERT", "UPDATE", "DELETE", "REPLACE") {
			return engine.EffectUnknown
		}
		// SELECT ... INTO @variable sets the connection's variables;
		// INTO OUTFILE or DUMPFILE writes a file on the server.
		for i, t := range tokens {
			if t.kind == tokWord && t.word == "INTO" && topLevel(tokens, i) {
				if i+1 < len(tokens) && tokens[i+1].kind == tokOther && tokens[i+1].word == "@" {
					return engine.EffectSession
				}
				return engine.EffectUnknown
			}
		}
		return engine.EffectRead
	case "SHOW", "HELP", "CHECKSUM", "CHECK", "DO", "HANDLER":
		return engine.EffectRead
	case "EXPLAIN", "DESCRIBE", "DESC":
		// EXPLAIN ANALYZE runs the statement it explains (MySQL), as does
		// MariaDB's ANALYZE statement.
		if has("ANALYZE") {
			return engine.EffectUnknown
		}
		return engine.EffectRead
	case "ANALYZE":
		// ANALYZE TABLE gathers statistics; ANALYZE SELECT, UPDATE or
		// DELETE runs the statement ("ANALYZE Statement", MariaDB).
		if second == "TABLE" || second == "NO_WRITE_TO_BINLOG" || second == "LOCAL" {
			return engine.EffectStructure
		}
		return engine.EffectUnknown
	case "INSERT", "REPLACE":
		return engine.EffectWrite
	case "UPDATE", "DELETE":
		if top("WHERE") {
			return engine.EffectWrite
		}
		return engine.EffectDestructive
	case "TRUNCATE", "DROP":
		return engine.EffectDestructive
	case "ALTER":
		// Besides dropping, a changed column type can cut values, another
		// storage engine (BLACKHOLE) can lose every row, and a converted
		// character set can lose characters.
		if has("DROP", "TRUNCATE", "DISCARD", "MODIFY", "CHANGE", "EXCHANGE", "COALESCE",
			"REORGANIZE", "CONVERT", "ENGINE", "REMOVE") {
			return engine.EffectDestructive
		}
		return engine.EffectStructure
	case "CREATE":
		return classifyCreate(tokens, semicolons)
	case "RENAME", "GRANT", "REVOKE", "OPTIMIZE":
		return engine.EffectStructure
	case "BEGIN":
		if second == "NOT" {
			return engine.EffectUnknown
		}
		return engine.EffectTransaction
	case "START":
		if second == "TRANSACTION" {
			return engine.EffectTransaction
		}
		return engine.EffectUnknown
	case "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "XA":
		return engine.EffectTransaction
	case "SET":
		if second == "STATEMENT" {
			// SET STATEMENT ... FOR runs the statement after FOR.
			for i, t := range tokens {
				if t.kind == tokWord && t.word == "FOR" && topLevel(tokens, i) && i+1 < len(tokens) {
					return classify(tokens[i+1:], m)
				}
			}
			return engine.EffectUnknown
		}
		// A global setting, a password or a default role outlives the
		// connection.
		if has("GLOBAL", "PERSIST", "PERSIST_ONLY", "PASSWORD", "DEFAULT") {
			return engine.EffectUnknown
		}
		return engine.EffectSession
	case "USE", "PREPARE", "DEALLOCATE", "UNLOCK":
		return engine.EffectSession
	}
	// CALL, EXECUTE, LOAD, LOCK, KILL, FLUSH, RESET, PURGE, INSTALL, REPAIR
	// and everything else.
	return engine.EffectUnknown
}

// topLevel reports whether token i stands outside every pair of parentheses.
func topLevel(tokens []token, i int) bool {
	depth := 0
	for _, t := range tokens[:i] {
		if t.kind == tokOther {
			if t.word == "(" {
				depth++
			} else if t.word == ")" && depth > 0 {
				depth--
			}
		}
	}
	return depth == 0
}

// classifyCreate classes a CREATE statement by the kind of object it makes.
func classifyCreate(tokens []token, semicolons bool) engine.Effect {
	replace := false
	kind := ""
	for i, t := range tokens[1:] {
		if t.kind != tokWord {
			continue
		}
		if i == 0 && t.word == "OR" {
			replace = true
			continue
		}
		switch t.word {
		case "TABLE", "DATABASE", "SCHEMA", "SEQUENCE", "USER", "ROLE", "SERVER", "INDEX",
			"VIEW", "PROCEDURE", "FUNCTION", "TRIGGER", "EVENT", "PACKAGE", "TABLESPACE", "SPATIAL":
			kind = t.word
		}
		if kind != "" {
			break
		}
	}
	routine := kind == "PROCEDURE" || kind == "FUNCTION" || kind == "TRIGGER" || kind == "EVENT" || kind == "PACKAGE"
	if semicolons && !routine {
		return engine.EffectUnknown
	}
	if replace && !routine && kind != "VIEW" {
		// CREATE OR REPLACE drops what is there first: a table with its
		// rows, a database with its tables, a user with its rights
		// ("CREATE TABLE", "CREATE DATABASE", "CREATE USER", MariaDB).
		return engine.EffectDestructive
	}
	if kind == "" {
		return engine.EffectUnknown
	}
	return engine.EffectStructure
}
