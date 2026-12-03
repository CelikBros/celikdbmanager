package mariadb

import (
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file reads SQL text only as far as two questions need: where one
// statement ends, and what kind of statement it is. It follows the engine's
// lexical rules: "Comment Syntax", "String Literals", "Identifier Names" and
// "SQL_MODE" (MariaDB), "Comments", "String Literals", "Schema Object Names"
// and "Server SQL Modes" (MySQL), and MariaDB's own lexer (sql/sql_lex.cc,
// MariaDB 11.8). It is not a parser, and it is written to fail in one
// direction: whatever it does not recognise is classed as unknown, and an
// unknown statement is asked about like a destructive one.
//
// What differs from other engines, and is followed here:
//   - Names are quoted with backticks; a double quote quotes a name only under
//     the ANSI_QUOTES mode and a string otherwise; under MSSQL (MariaDB)
//     square brackets quote a name as well.
//   - A backslash escapes the next character inside both kinds of string unless
//     the NO_BACKSLASH_ESCAPES mode is set. A quote may also be written twice.
//   - "#" starts a comment to the end of the line; "--" does only when a space
//     or a control character follows it, DEL (0x7F) included ("2--1" is a
//     subtraction). Both end at a line feed or a NUL byte, not at a carriage
//     return. Checked on the lab's MariaDB 11.8 for every byte from 0x01 to
//     0x7F and for the first byte of characters beyond ASCII, which never
//     start a comment, under utf8mb4, utf8mb3, latin1 and ascii.
//   - Block comments do not nest (checked on the lab's MariaDB 11.8).
//   - /*! ... */ and /*M! ... */ are executed comments: the server may run what
//     is inside. Without a version number after the "!", MariaDB always runs
//     the content, and it is read here as code; a plain comment inside one ends
//     at its own "*/" and the next "*/" closes the executed part (checked on
//     the lab's MariaDB 11.8). With a version number the server runs the
//     content or skips it as a comment by rules of its own: MariaDB 11.8 runs
//     /*!50699, skips /*!50700 to /*!99999 as MySQL's, and skips a /*M! version
//     above its own (checked on the lab's MariaDB 11.8); MySQL reads /*M! as a
//     plain comment. Neither reading can be relied on, so a statement holding
//     a versioned executed comment, or any /*M!, is classed unknown.
//   - There are no dollar-quoted strings.
//   - The bodies of routines, triggers and events, and compound statements
//     (BEGIN NOT ATOMIC ... END, IF ... END IF, CASE, LOOP, WHILE, REPEAT,
//     FOR), hold semicolons that do not end the statement.
//
// DELIMITER is a command of the engine's command-line client, not of the
// server. The console understands it the way that client does (client/mysql.cc,
// add_line and read_and_execute), so that a script written for the client
// splits the same way here: a line whose first word, where no statement has
// begun, is DELIMITER sets the text that ends statements from then on, and is
// itself never sent. While the delimiter is not ";", it ends a statement
// wherever it stands outside strings, quoted names and plain comments, also
// right after a word ("END$$", "END//") and inside an executed comment, and a
// semicolon ends nothing, exactly as in that client.
//
// Under the ORACLE and MSSQL modes (MariaDB), DB2, MAXDB and POSTGRESQL, under
// a mode this file does not know, and when the connection reads its text in a
// character set other than utf8mb4, utf8mb3, ascii or latin1, every statement is
// classed unknown. In a multi-byte character set such as gbk, big5, sjis,
// cp932 or gb18030 the second byte of a character may be a backslash, so the
// UTF-8 text the tool sends is read differently from here ("Supported
// Character Sets and Collations").

// mode is what the connection's settings change about reading a statement.
type mode struct {
	backslashes bool // a backslash escapes inside a string
	ansiQuotes  bool // a double quote quotes a name
	brackets    bool // [ and ] quote a name (MSSQL)
	// opaque: the engine reads another language, or the text in another
	// character set, and every statement is classed unknown.
	opaque bool
}

// knownModes are the names @@sql_mode may hold whose effect on reading a text
// is known: none, except those handled in modeOf. "SQL_MODE" (MariaDB),
// "Server SQL Modes" (MySQL).
var knownModes = map[string]bool{
	"": true, "ALLOW_INVALID_DATES": true, "ANSI": true, "ANSI_QUOTES": true,
	"EMPTY_STRING_IS_NULL": true, "ERROR_FOR_DIVISION_BY_ZERO": true, "HIGH_NOT_PRECEDENCE": true,
	"IGNORE_BAD_TABLE_OPTIONS": true, "IGNORE_SPACE": true, "MYSQL323": true, "MYSQL40": true,
	"NO_AUTO_CREATE_USER": true, "NO_AUTO_VALUE_ON_ZERO": true, "NO_BACKSLASH_ESCAPES": true,
	"NO_DIR_IN_CREATE": true, "NO_ENGINE_SUBSTITUTION": true, "NO_FIELD_OPTIONS": true,
	"NO_KEY_OPTIONS": true, "NO_TABLE_OPTIONS": true, "NO_UNSIGNED_SUBTRACTION": true,
	"NO_ZERO_DATE": true, "NO_ZERO_IN_DATE": true, "ONLY_FULL_GROUP_BY": true,
	"PAD_CHAR_TO_FULL_LENGTH": true, "PIPES_AS_CONCAT": true, "REAL_AS_FLOAT": true,
	"SIMULTANEOUS_ASSIGNMENT": true, "STRICT_ALL_TABLES": true, "STRICT_TRANS_TABLES": true,
	"TIME_ROUND_FRACTIONAL": true, "TIME_TRUNCATE_FRACTIONAL": true, "TRADITIONAL": true,
}

// modeOf reads the value of @@sql_mode, a list of names separated by commas.
// The server writes a combined mode out into its parts (checked on the lab's
// MariaDB 11.8: MSSQL reads back as PIPES_AS_CONCAT,ANSI_QUOTES,IGNORE_SPACE,
// MSSQL,...).
func modeOf(sqlMode string) mode {
	m := mode{backslashes: true}
	for _, name := range strings.Split(strings.ToUpper(sqlMode), ",") {
		switch name = strings.TrimSpace(name); name {
		case "NO_BACKSLASH_ESCAPES":
			m.backslashes = false
		case "ANSI_QUOTES", "ANSI":
			m.ansiQuotes = true
		case "MSSQL":
			m.brackets = true
			m.opaque = true
		case "ORACLE", "DB2", "MAXDB", "POSTGRESQL":
			m.opaque = true
		default:
			if !knownModes[name] {
				m.opaque = true
			}
		}
	}
	return m
}

// withCharset narrows a mode by the connection's @@character_set_client.
func (m mode) withCharset(charset string) mode {
	switch strings.ToLower(charset) {
	case "utf8mb4", "utf8mb3", "utf8", "ascii", "latin1":
	default:
		m.opaque = true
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
	// word is the upper-case text of a tokWord, the character of a
	// tokOther, the text of a tokQuoted with its quotes.
	word       string
	start, end int
	// open marks a string or quoted name that the text ends inside.
	open bool
	// versioned marks the opening marker of an executed comment with a
	// version number, or of any /*M! comment.
	versioned bool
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
	// delim is the client's delimiter while it is not ";": a word or a
	// number ends where it begins.
	delim string
}

// lineEnd returns where a "#" or "--" comment that starts at j ends: at a line
// feed or a NUL byte (sql_lex.cc, MY_LEX_COMMENT).
func lineEnd(s string, j int) int {
	for j < len(s) && s[j] != '\n' && s[j] != 0 {
		j++
	}
	return j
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
			l.i = lineEnd(s, l.i)
			if l.i < n && s[l.i] == 0 {
				return
			}
		case c == '-' && l.i+1 < n && s[l.i+1] == '-' && (l.i+2 == n || s[l.i+2] <= ' ' || s[l.i+2] == 0x7f):
			// A space or a control character after the dashes:
			// sql_lex.cc, MY_LEX_MINUS_OR_COMMENT (my_isspace,
			// my_iscntrl).
			l.i = lineEnd(s, l.i)
			if l.i < n && s[l.i] == 0 {
				return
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

// atDelim reports whether the client's delimiter starts at j.
func (l *lexer) atDelim(j int) bool {
	return l.delim != "" && strings.HasPrefix(l.s[j:], l.delim)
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
	str := func(quote byte, escapes bool) (int, bool) {
		j := l.i + 1
		for j < n {
			switch {
			case escapes && s[j] == '\\':
				j += 2
			case s[j] == quote:
				if j+1 < n && s[j+1] == quote {
					j += 2
				} else {
					return j + 1, true
				}
			default:
				j++
			}
		}
		return n, false
	}
	var t token
	switch {
	case c == '/' && l.execOpener():
		j := l.i + 3
		maria := s[l.i+2] == 'M'
		if maria {
			j++
		}
		digits := j
		for j < n && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		l.exec++
		t = token{kind: tokMarker, start: start, end: j, versioned: maria || j > digits}
	case c == '*' && l.exec > 0 && l.i+1 < n && s[l.i+1] == '/':
		l.exec--
		t = token{kind: tokMarker, start: start, end: l.i + 2}
	case c == '\'':
		end, ok := str('\'', l.m.backslashes)
		t = token{kind: tokString, start: start, end: end, open: !ok}
	case c == '"' && l.m.ansiQuotes:
		end, ok := str('"', false)
		t = token{kind: tokQuoted, word: s[start:end], start: start, end: end, open: !ok}
	case c == '"':
		end, ok := str('"', l.m.backslashes)
		t = token{kind: tokString, start: start, end: end, open: !ok}
	case c == '`':
		end, ok := str('`', false)
		t = token{kind: tokQuoted, word: s[start:end], start: start, end: end, open: !ok}
	case c == '[' && l.m.brackets:
		// sql_lex.cc: under MSSQL, [ starts a name delimited by ].
		end, ok := str(']', false)
		t = token{kind: tokQuoted, word: s[start:end], start: start, end: end, open: !ok}
	case isWordStart(c):
		j := l.i + 1
		for j < n && isWordPart(s[j]) && !l.atDelim(j) {
			j++
		}
		t = token{kind: tokWord, word: strings.ToUpper(s[l.i:j]), start: start, end: j}
	case c >= '0' && c <= '9':
		j := l.i + 1
		for j < n && (isWordPart(s[j]) || s[j] == '.') && !l.atDelim(j) {
			j++
		}
		t = token{kind: tokOther, word: "0", start: start, end: j}
	default:
		t = token{kind: tokOther, word: string(c), start: start, end: l.i + 1}
	}
	l.i = t.end
	return t, true
}

// atLineStart reports whether only spaces and tabs stand between the start of
// the line and position i.
func atLineStart(s string, i int) bool {
	for i > 0 {
		i--
		switch s[i] {
		case ' ', '\t':
		case '\n':
			return true
		default:
			return false
		}
	}
	return true
}

// split cuts a script into statements.
func split(script string, m mode) []engine.Statement {
	l := &lexer{s: script, m: m}
	var out []engine.Statement
	var current []token
	flush := func() {
		if len(current) > 0 {
			start, end := current[0].start, current[len(current)-1].end
			text := script[start:end]
			out = append(out, engine.Statement{Text: text, Offset: start, Effect: classifyText(text, current, m)})
		}
		current = nil
	}
	var b blocks
	parens := 0
	for {
		l.skip()
		if l.i >= len(script) {
			break
		}
		if l.delim != "" && l.atDelim(l.i) {
			// The client sends what came before as a text of its own,
			// which the server reads from a fresh start.
			l.i += len(l.delim)
			l.exec = 0
			flush()
			b = blocks{}
			parens = 0
			continue
		}
		t, ok := l.next()
		if !ok {
			break
		}
		if len(current) == 0 && t.kind == tokWord && t.word == "DELIMITER" && atLineStart(script, t.start) {
			// The client's command: the rest of the line names the new
			// delimiter, its first run of characters without white space.
			end := strings.IndexByte(script[t.end:], '\n')
			if end < 0 {
				end = len(script)
			} else {
				end += t.end
			}
			if fields := strings.Fields(script[t.end:end]); len(fields) > 0 {
				l.delim = fields[0]
				if l.delim == ";" {
					l.delim = ""
				}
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
				if l.delim == "" && parens == 0 && l.exec == 0 && b.depth(current) == 0 {
					flush()
					b = blocks{}
					continue
				}
			}
		}
		current = append(current, t)
	}
	flush()
	return out
}

// whole reads a text as one statement, without cutting it anywhere, and
// returns its tokens.
func whole(text string, m mode) []token {
	l := &lexer{s: text, m: m}
	var tokens []token
	for {
		t, ok := l.next()
		if !ok {
			return tokens
		}
		tokens = append(tokens, t)
	}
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

// blocks counts the compound blocks open in a statement's tokens. It reads
// each token once, so that a statement with many semicolons costs no more than
// its length.
type blocks struct {
	open int // blocks open after the tokens read so far
	read int // tokens read so far
}

// depth reads the tokens appended since the last call and returns the number
// of blocks still open. Every pair of parentheses among them is closed: depth
// is asked only where the statement stands outside all parentheses.
func (b *blocks) depth(tokens []token) int {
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
	// commas records, for each "(" among the new tokens, whether its pair
	// of parentheses holds a comma at its own level.
	commas := make(map[int]bool)
	var stack []int
	for i := b.read; i < len(tokens); i++ {
		switch other(i) {
		case "(":
			stack = append(stack, i)
		case ",":
			if len(stack) > 0 {
				commas[stack[len(stack)-1]] = true
			}
		case ")":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	first := 0
	for first < len(tokens) && tokens[first].kind == tokMarker {
		first++
	}
	for i := b.read; i < len(tokens); i++ {
		t := tokens[i]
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
					b.open++
				}
			case word(i-1) == "XA":
			default:
				b.open++
			}
		case "CASE", "LOOP", "WHILE":
			if !afterEnd {
				b.open++
			}
		case "REPEAT":
			// REPEAT( is the string function.
			if !afterEnd && other(i+1) != "(" {
				b.open++
			}
		case "IF":
			// IF(a, b, c) is the function: its parentheses hold commas at
			// their own level. IF EXISTS and END IF open nothing. The
			// statement IF stands where a statement begins.
			if !afterEnd && startsStatement(tokens, i, true) && !(other(i+1) == "(" && commas[i+1]) {
				b.open++
			}
		case "FOR":
			if !afterEnd && startsStatement(tokens, i, false) {
				b.open++
			}
		case "END":
			if b.open > 0 {
				b.open--
			}
		}
	}
	b.read = len(tokens)
	return b.open
}

// classifyText classes a statement read from its text and tokens.
func classifyText(text string, tokens []token, m mode) engine.Effect {
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		// The tool sends UTF-8; bytes that are not are read by rules of
		// the character set this file does not follow.
		return engine.EffectUnknown
	}
	return classify(tokens, m)
}

// classify says what one statement does, from its words. See the top of the
// file: doubt is always EffectUnknown.
func classify(all []token, m mode) engine.Effect {
	if m.opaque {
		return engine.EffectUnknown
	}
	tokens := make([]token, 0, len(all))
	for _, t := range all {
		if t.versioned || t.open {
			return engine.EffectUnknown
		}
		if t.kind != tokMarker {
			tokens = append(tokens, t)
		}
	}
	semicolons := false
	for _, t := range tokens {
		semicolons = semicolons || isOther(t, ";")
	}
	if len(tokens) > 0 && tokens[0].kind == tokWord && tokens[0].word != "CREATE" && semicolons {
		// More than one statement in one text: a compound statement that
		// runs at once, or a script cut where the server would not cut it.
		return engine.EffectUnknown
	}
	// SET STATEMENT ... FOR runs the statement after FOR, read as part of
	// the same text under the connection's own sql_mode (checked on the
	// lab's MariaDB 11.8).
	for len(tokens) > 1 && isWord(tokens[0], "SET") && isWord(tokens[1], "STATEMENT") {
		at := -1
		depth := 0
		for i, t := range tokens {
			if t.kind == tokOther {
				if t.word == "(" {
					depth++
				} else if t.word == ")" && depth > 0 {
					depth--
				}
			}
			if depth == 0 && isWord(t, "FOR") {
				at = i
				break
			}
		}
		if at < 0 || at+1 >= len(tokens) {
			return engine.EffectUnknown
		}
		tokens = tokens[at+1:]
	}
	if len(tokens) == 0 || tokens[0].kind != tokWord {
		return engine.EffectUnknown
	}
	return calls(tokens, words(tokens, semicolons))
}

func isWord(t token, w string) bool  { return t.kind == tokWord && t.word == w }
func isOther(t token, w string) bool { return t.kind == tokOther && t.word == w }

// words classes a statement by its words.
func words(tokens []token, semicolons bool) engine.Effect {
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
	second := ""
	if len(tokens) > 1 && tokens[1].kind == tokWord {
		second = tokens[1].word
	}

	first := tokens[0].word
	switch first {
	case "SELECT", "VALUES", "TABLE", "WITH":
		// A query may change rows in a part of its own (MySQL: WITH ...
		// DELETE); telling which rows would take a parser.
		if first == "WITH" && has("INSERT", "UPDATE", "DELETE", "REPLACE") {
			return engine.EffectUnknown
		}
		// SELECT ... INTO @variable sets the connection's variables;
		// INTO OUTFILE or DUMPFILE writes a file on the server.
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
			if depth == 0 && isWord(t, "INTO") {
				if i+1 < len(tokens) && isOther(tokens[i+1], "@") {
					return engine.EffectSession
				}
				return engine.EffectUnknown
			}
		}
		return engine.EffectRead
	case "SHOW", "HELP", "CHECKSUM", "CHECK", "HANDLER":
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
		if condition(tokens) {
			return engine.EffectWrite
		}
		return engine.EffectDestructive
	case "TRUNCATE", "DROP":
		return engine.EffectDestructive
	case "ALTER":
		// Besides dropping, a changed column type can cut values, another
		// storage engine (BLACKHOLE) can lose every row, a converted
		// character set can lose characters, and ALTER IGNORE deletes the
		// rows that break a new unique key ("ALTER TABLE", IGNORE; checked
		// on the lab's MariaDB 11.8).
		if has("DROP", "TRUNCATE", "DISCARD", "MODIFY", "CHANGE", "EXCHANGE", "COALESCE",
			"REORGANIZE", "CONVERT", "ENGINE", "REMOVE", "IGNORE") {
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
	case "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE":
		return engine.EffectTransaction
	case "XA":
		// XA COMMIT and XA ROLLBACK end a prepared transaction, possibly
		// another session's; XA RECOVER lists them ("XA Transactions").
		switch second {
		case "COMMIT", "ROLLBACK", "PREPARE", "RECOVER":
			return engine.EffectUnknown
		}
		return engine.EffectTransaction
	case "SET":
		// A global setting, a password or a default role outlives the
		// connection.
		if has("GLOBAL", "PERSIST", "PERSIST_ONLY", "PASSWORD", "DEFAULT") {
			return engine.EffectUnknown
		}
		return engine.EffectSession
	case "USE", "PREPARE", "DEALLOCATE", "UNLOCK":
		return engine.EffectSession
	}
	// DO (which runs its expressions only for what they do), CALL, EXECUTE,
	// LOAD, LOCK, KILL, FLUSH, RESET, PURGE, INSTALL, REPAIR and everything
	// else.
	return engine.EffectUnknown
}

// condition reports whether an UPDATE or DELETE has a WHERE clause of its own:
// the word WHERE outside parentheses, not as a name and not as the last word.
// WHERE is a reserved word and stands as a name only after a point (t.where)
// or as a user variable after "@" (@where, @@where); "AS where" and "@ where"
// are refused by the server (checked on the lab's MariaDB 11.8).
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
		if prev := tokens[i-1]; isOther(prev, ".") || isOther(prev, "@") {
			continue
		}
		return true
	}
	return false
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
	if kind == "EVENT" {
		// An event runs its body later, on its schedule, at once if the
		// schedule says so ("CREATE EVENT").
		return engine.EffectUnknown
	}
	routine := kind == "PROCEDURE" || kind == "FUNCTION" || kind == "TRIGGER" || kind == "PACKAGE"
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

// acting lists built-in functions that act when they are called: taking a
// sequence's next value or setting it ("Sequence Functions", MariaDB), taking
// and releasing named locks and setting the value LAST_INSERT_ID() returns
// ("Miscellaneous Functions", MariaDB; "Locking Functions" and "Information
// Functions", MySQL). A statement that calls one is not a read. A stored
// function the person wrote may act too, and nothing in the text tells.
var acting = map[string]engine.Effect{
	"NEXTVAL":           engine.EffectWrite,
	"SETVAL":            engine.EffectWrite,
	"GET_LOCK":          engine.EffectSession,
	"RELEASE_LOCK":      engine.EffectSession,
	"RELEASE_ALL_LOCKS": engine.EffectSession,
	"LAST_INSERT_ID":    engine.EffectSession,
}

// callName returns the name of a function called by token i: a name, plain or
// quoted, followed by "(" (the server takes `get_lock`( and GET_LOCK ( as the
// built-in function; checked on the lab's MariaDB 11.8).
func callName(tokens []token, i int) string {
	if i+1 >= len(tokens) || !isOther(tokens[i+1], "(") {
		return ""
	}
	t := tokens[i]
	switch {
	case t.kind == tokWord:
		return t.word
	case t.kind == tokQuoted && len(t.word) >= 2:
		q := t.word[len(t.word)-1:]
		return strings.ToUpper(strings.ReplaceAll(t.word[1:len(t.word)-1], q+q, q))
	}
	return ""
}

// calls lowers a statement's class by what it calls: an acting function, NEXT
// VALUE FOR a sequence (a write), or an assignment to a user variable with :=
// ("Assignment Operators", a session change). Unknown and destructive
// statements are asked about already.
func calls(tokens []token, e engine.Effect) engine.Effect {
	if e == engine.EffectUnknown || e == engine.EffectDestructive {
		return e
	}
	lower := func(act engine.Effect) {
		switch {
		case e == engine.EffectRead:
			e = act
		case e == engine.EffectSession && act == engine.EffectWrite:
			e = act
		}
	}
	for i, t := range tokens {
		name := callName(tokens, i)
		if act, ok := acting[name]; ok {
			// LAST_INSERT_ID() only reads; with an argument it sets.
			if name == "LAST_INSERT_ID" && i+2 < len(tokens) && isOther(tokens[i+2], ")") {
				continue
			}
			lower(act)
		}
		if isWord(t, "NEXT") && i+2 < len(tokens) && isWord(tokens[i+1], "VALUE") && isWord(tokens[i+2], "FOR") {
			lower(engine.EffectWrite)
		}
		if isOther(t, ":") && i+1 < len(tokens) && isOther(tokens[i+1], "=") {
			lower(engine.EffectSession)
		}
	}
	return e
}
