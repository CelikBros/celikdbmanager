package postgres

import (
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file reads SQL text only as far as two questions need: where one
// statement ends, and what kind of statement it is. It follows "Lexical
// Structure" in the documentation and the server's own lexer
// (src/backend/parser/scan.l of PostgreSQL 17): white space, "--" comments that
// end at a line feed or a carriage return, nested block comments, plain
// strings, E'' strings, B'' and X'' strings (no escapes, no doubled quote),
// N'' strings, U&'' strings and U&"" names, the continuation of a string over a
// line break, dollar-quoted strings, quoted names and numbered parameters. It is
// not a parser, and it is written to fail in one direction: whatever it does not
// recognise is classed as unknown, and an unknown statement is asked about like
// a destructive one.
//
// The console sends every statement with the extended query protocol, where
// the server refuses a text that holds more than one command ("Message Flow",
// "Extended Query": the query string of a Parse message cannot include more
// than one SQL statement; checked on the lab's 17.12). A text this file cuts
// wrongly therefore fails as a whole and runs nothing; the classes (classify.go)
// must still never be more optimistic than the text.

type tokenKind int

const (
	tokWord tokenKind = iota + 1
	tokString
	tokQuoted
	tokOther
	// tokParam is a numbered parameter, $1.
	tokParam
)

type token struct {
	kind tokenKind
	// word is the upper-case text of a tokWord, the character of a tokOther,
	// the text of a tokQuoted with its quotes.
	word       string
	start, end int
	// open marks a string, quoted name or dollar-quoted string that the text
	// ends inside.
	open bool
	// unicode marks a U&"..." name, whose text may hold escapes.
	unicode bool
	// touch marks a token that touches its neighbour where the server's
	// lexer may cut the text otherwise than this file (touching, below): the
	// statement is classed unknown.
	touch bool
	// unread marks a byte that is not on the list of what this file reads
	// (above isPunctuation): the statement is classed unknown.
	unread bool
}

// Where two tokens touch, with nothing between them, the server's lexer and
// this file's can disagree on where one ends and the next begins; a word the
// server reads there, and this file does not, is a word the classes never see
// (the fourth review of 4 December 2026, its C1, on the other engine: a number
// directly followed by a word hid INTO, ENGINE and WHERE). Every pair of tokens
// that can touch is listed here, with what this file does (scan.l of
// PostgreSQL 17; checked on the lab's 17.12, TestTouchingTokensAsTheServerReadsThem):
//
//   - A number and what follows it. A number is read here as scan.l reads it
//     (numberEnd): decinteger with single underscores between digits,
//     hexinteger, octinteger and bininteger (0x, 0o, 0b in either case),
//     numeric (one point, digits on either side) and real (an exponent with an
//     optional sign). A number directly followed by a letter, a digit, "_",
//     "$", a byte from 0x80 up, "." or a quote asks. PostgreSQL 15 and later
//     refuse such a text ("trailing junk after numeric literal": 1.5INTO,
//     1e5x, 0x1Fzq, 1__0, 1e+zq), but versions before 15 read 1.5INTO as a
//     number and the word INTO (the release notes of 15, "Prevent numeric
//     literals from having non-numeric trailing characters"), and 1$$x$$, 1'x'
//     and 1..2 are a number and a second token on every version. A numbered
//     parameter ($1) directly followed by the same asks for the same reason
//     (param_junk).
//   - A word and a quote. A word directly followed by a quote asks, except the
//     prefixes the documentation names ("Lexical Structure"): E'...', B'...',
//     X'...' and U&'...' (and U&"..."), read here as one token as scan.l reads
//     them (xestart, xbstart, xhstart, xusstart, xuistart), and N'...', read
//     here as the word N and a plain string, which is how the server reads it
//     (xnstart: a plain string after the N). A word and a type name before a
//     string (date'2024-01-01', a typed literal) is read by the server as here
//     but asks all the same.
//   - A string, a quoted name or a dollar-quoted string and what follows it.
//     Directly followed by a letter, a digit, "_", "$", a byte from 0x80 up or
//     a quote it asks: 'a'zq names a column zq, as it would here, and asks all
//     the same. A doubled quote inside a string ('a''b') and the continuation
//     of a string over a line break are part of it.
//   - A word and a number cannot touch: digits are part of a word. A point and
//     a number: .5 is one number for the server and a point and a number here;
//     the number's end is checked as above, so .5INTO and t.1e1x ask.

// Every byte, outside strings, quoted names and comments, where a token
// begins, is read here only if it is on the list below; any other byte makes
// the statement unknown (the fifth review of 4 December 2026, its C1, found on
// the other engine a byte its lexer read as one thing and this file as
// another). The list follows scan.l of PostgreSQL 17, rule by rule:
//
//   - space, [ \t\n\r\f\v]: white space.
//   - ident_start, [A-Za-z\200-\377_]: a word (isWordStart); E, B, X, N and U&
//     before a quote start a string or a name with a prefix (xestart, xbstart,
//     xhstart, xnstart, xusstart, xuistart), read as scan.l reads them.
//   - digit: a number (numberEnd).
//   - "'" (xqstart) and the double quote (xdstart): a string or a quoted name.
//   - "$": a numbered parameter (param, $1), or a dollar-quoted string
//     (dolqdelim, $$ or $tag$ with a tag that starts with ident_start). A "$"
//     that is neither (dolqfailed, which scan.l hands to the grammar as the
//     one byte "$", or $1a, param_junk) asks.
//   - self, [,()\[\].;\:\+\-\*\/\%\^\<\>\=], and the other op_chars,
//     [\~\!\@\#\^\&\|\`\?\+\-\*\/\%\<\>\=]: each read here as a token of one
//     byte. "--" starts a comment and "/*" a nested comment wherever they
//     stand, inside a run of operator characters too: the operator rule cuts
//     its match before either ("operator", scan.l), and the comment rules come
//     first where both match as far (whitespace, xcstart), as here.
//
// The operators of more than one byte, "::" (typecast), ".." (dot_dot), ":="
// (colon_equals), "=>" (equals_greater), "<=", ">=", "<>", "!=", and every
// free-form operator ({operator}, a run of op_chars: @>, ?|, #-, ~~*,
// ||, &&), are made of the bytes of self and op_chars only: read byte by byte
// here they neither hide a word nor make one, since none of their bytes can
// be part of a word, a number, a string or a name. OPERATOR(schema.op) is a
// word, parentheses, a name, a point and operator bytes, read token by token
// as the server reads it.
//
// Not on the list, and asked about wherever they stand outside strings,
// quoted names and comments: the backslash, "{", "}" ("other", which scan.l
// hands to the grammar as one byte and the grammar refuses), the control bytes
// 0x01 to 0x08, 0x0E to 0x1F and 0x7F (the same), and 0x00, which the
// protocol cannot carry inside a query (classify refuses it besides). The
// list is held to the server's own reading by TestEveryByteAsTheServerReadsIt
// (review5_test.go): every byte, and every pair of bytes of ASCII
// punctuation, directly before a word and between two words.

// punctuation are the bytes of self and op_chars, each read here as a token
// of one byte (the list above).
const punctuation = ",()[].;:+-*/%^<>=~!@#&|`?"

// isPunctuation reports whether a byte is on the list of punctuation.
func isPunctuation(c byte) bool {
	return c != 0 && strings.IndexByte(punctuation, c) >= 0
}

// reading is what the connection's settings change about reading a text.
type reading struct {
	// backslashes: a backslash escapes inside a plain string, which is so
	// only when standard_conforming_strings is off ("String Constants").
	backslashes bool
	// foreign: client_encoding is not UTF8. The server converts the text
	// from that encoding before reading it, and in SJIS, BIG5, GBK, UHC,
	// GB18030, JOHAB and SHIFT_JIS_2004 the second byte of a character may be
	// a backslash or a quote ("Character Set Support"). The tool sends UTF-8;
	// read in another encoding the text is not what this file reads, so every
	// statement is classed unknown. On the lab's 17.12, under SJIS, the UTF-8
	// text UPDATE t SET n = E'Ã\', a = 0 --' WHERE id = 1 changed every row.
	foreign bool
}

func isWordStart(c byte) bool {
	return c == '_' || c >= 0x80 || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isWordPart(c byte) bool {
	return isWordStart(c) || c == '$' || (c >= '0' && c <= '9')
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// touches reports whether the byte at j would be read by the server as part
// of, or as the start of, a word, a number, a string or a quoted name directly
// after the token that ends at j (touching): letters, digits, "_", "$", bytes
// from 0x80 up and quotes; after a number also ".".
func touches(s string, j int, number bool) bool {
	if j >= len(s) {
		return false
	}
	c := s[j]
	return isWordPart(c) || c == '\'' || c == '"' || (number && c == '.')
}

// numberEnd returns where the number that starts at i ends as scan.l of
// PostgreSQL 17 reads it, and false where the server refuses the text from i
// as no number (hexfail, octfail, binfail).
func numberEnd(s string, i int) (int, bool) {
	n := len(s)
	// digits reads {digit}(_?{digit})* from j, whose byte is a digit of the
	// base.
	digits := func(j int, digit func(byte) bool) int {
		for j++; j < n; j++ {
			if digit(s[j]) {
				continue
			}
			if s[j] == '_' && j+1 < n && digit(s[j+1]) {
				continue
			}
			break
		}
		return j
	}
	if s[i] == '0' && i+1 < n {
		var digit func(byte) bool
		switch s[i+1] {
		case 'x', 'X':
			digit = func(c byte) bool { return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') }
		case 'o', 'O':
			digit = func(c byte) bool { return c >= '0' && c <= '7' }
		case 'b', 'B':
			digit = func(c byte) bool { return c == '0' || c == '1' }
		}
		if digit != nil {
			// hexinteger, octinteger, bininteger: 0[xX](_?{hexdigit})+.
			j := i + 2
			if j < n && s[j] == '_' {
				j++
			}
			if j >= n || !digit(s[j]) {
				return j, false
			}
			return digits(j, digit), true
		}
	}
	j := digits(i, isDigit)
	if j < n && s[j] == '.' {
		if j+1 < n && s[j+1] == '.' {
			// numericfail: the integer, and two points after it.
			return j, true
		}
		j++
		if j < n && isDigit(s[j]) {
			j = digits(j, isDigit)
		}
	}
	if j < n && (s[j] == 'e' || s[j] == 'E') {
		k := j + 1
		if k < n && (s[k] == '+' || s[k] == '-') {
			k++
		}
		if k < n && isDigit(s[k]) {
			return digits(k, isDigit), true
		}
		// realfail: the server refuses it; the "e" touches the number.
	}
	return j, true
}

// isSpace is scan.l's "space": [ \t\n\r\f\v].
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// lex cuts a script into tokens, leaving out white space and comments.
// backslashes says whether a backslash escapes inside a plain string.
func lex(script string, backslashes bool) []token {
	var tokens []token
	n := len(script)
	i := 0

	// lineComment returns where a "--" comment that starts at j ends: at a
	// line feed or a carriage return (scan.l: comment is "--"{non_newline}*,
	// non_newline is [^\n\r]).
	lineComment := func(j int) int {
		for j < n && script[j] != '\n' && script[j] != '\r' {
			j++
		}
		return j
	}
	// continuation returns the position of the quote that continues a string
	// ended just before j, or -1. Two string constants separated only by
	// white space that holds at least one line break are one constant
	// (scan.l: quotecontinue, "String Constants"), read in the same way as
	// the first part: after E'...' the next part also takes escapes.
	continuation := func(j int) int {
		newline := false
		for j < n {
			c := script[j]
			switch {
			case c == ' ' || c == '\t' || c == '\f' || c == '\v':
				j++
			case c == '\n' || c == '\r':
				newline = true
				j++
			case c == '-' && j+1 < n && script[j+1] == '-':
				j = lineComment(j)
			case c == '\'' && newline:
				return j
			default:
				return -1
			}
		}
		return -1
	}
	// str reads a string constant whose opening quote is at q. escapes: a
	// backslash takes the next byte with it. doubled: two quotes stand for
	// one (not so in B'' and X'' strings, scan.l: xbinside, xhinside).
	str := func(q int, escapes, doubled bool) (int, bool) {
		j := q + 1
		for {
			for j < n {
				c := script[j]
				if escapes && c == '\\' {
					j += 2
					continue
				}
				if c == '\'' {
					if doubled && j+1 < n && script[j+1] == '\'' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			if j >= n {
				return n, false
			}
			j++
			if k := continuation(j); k >= 0 {
				j = k + 1
				continue
			}
			return j, true
		}
	}
	// quoted reads a quoted name whose opening quote is at q.
	quoted := func(q int) (int, bool) {
		j := q + 1
		for j < n {
			if script[j] == '"' {
				if j+1 < n && script[j+1] == '"' {
					j += 2
					continue
				}
				return j + 1, true
			}
			j++
		}
		return n, false
	}
	add := func(t token) {
		tokens = append(tokens, t)
		i = t.end
	}
	// quotedAdd adds a string, a quoted name or a dollar-quoted string, marked
	// when it touches what follows it (touching).
	quotedAdd := func(t token) {
		if !t.open && touches(script, t.end, false) {
			t.touch = true
		}
		add(t)
	}

	for i < n {
		c := script[i]
		switch {
		case isSpace(c):
			i++
		case c == '-' && i+1 < n && script[i+1] == '-':
			i = lineComment(i)
		case c == '/' && i+1 < n && script[i+1] == '*':
			// Block comments nest.
			depth := 1
			i += 2
			for i < n && depth > 0 {
				switch {
				case script[i] == '/' && i+1 < n && script[i+1] == '*':
					depth++
					i += 2
				case script[i] == '*' && i+1 < n && script[i+1] == '/':
					depth--
					i += 2
				default:
					i++
				}
			}
		case c == '\'':
			// A plain string keeps its text with its quotes (setConfig).
			end, ok := str(i, backslashes, true)
			quotedAdd(token{kind: tokString, word: script[i:end], start: i, end: end, open: !ok})
		case c == '"':
			end, ok := quoted(i)
			quotedAdd(token{kind: tokQuoted, word: script[i:end], start: i, end: end, open: !ok})
		case c == '$' && i+1 < n && isDigit(script[i+1]):
			// A numbered parameter: scan.l's param.
			j := i + 1
			for j < n && isDigit(script[j]) {
				j++
			}
			add(token{kind: tokParam, word: "$", start: i, end: j, touch: touches(script, j, true)})
		case c == '$':
			// A dollar-quoted string: $tag$ ... $tag$, the tag empty or
			// shaped like a name without a dollar sign (scan.l: dolqdelim).
			j := i + 1
			for j < n && isWordPart(script[j]) && script[j] != '$' {
				j++
			}
			if j < n && script[j] == '$' && (j == i+1 || isWordStart(script[i+1])) {
				tag := script[i : j+1]
				end, ok := n, false
				if k := strings.Index(script[j+1:], tag); k >= 0 {
					end, ok = j+1+k+len(tag), true
				}
				quotedAdd(token{kind: tokString, start: i, end: end, open: !ok})
			} else {
				add(token{kind: tokOther, word: "$", start: i, end: i + 1, unread: true})
			}
		case isWordStart(c):
			j := i + 1
			for j < n && isWordPart(script[j]) {
				j++
			}
			word := strings.ToUpper(script[i:j])
			// A one-letter prefix right before a quote makes another
			// kind of string (scan.l: xestart, xbstart, xhstart, xusstart,
			// xuistart). N'' is a plain string and needs nothing here.
			if j < n && script[j] == '\'' {
				switch word {
				case "E":
					end, ok := str(j, true, true)
					quotedAdd(token{kind: tokString, start: i, end: end, open: !ok})
					continue
				case "B", "X":
					end, ok := str(j, false, false)
					quotedAdd(token{kind: tokString, start: i, end: end, open: !ok})
					continue
				}
			}
			if word == "U" && j+1 < n && script[j] == '&' {
				switch script[j+1] {
				case '\'':
					// Escapes of a U&'' string are read after the string
					// ends; inside it only a doubled quote counts.
					end, ok := str(j+1, false, true)
					quotedAdd(token{kind: tokString, start: i, end: end, open: !ok})
					continue
				case '"':
					end, ok := quoted(j + 1)
					quotedAdd(token{kind: tokQuoted, start: i, end: end, open: !ok, unicode: true})
					continue
				}
			}
			// A word directly followed by a quote asks, but N'...'
			// (touching).
			touch := j < n && (script[j] == '"' || (script[j] == '\'' && word != "N"))
			add(token{kind: tokWord, word: word, start: i, end: j, touch: touch})
		case isDigit(c):
			// A number as scan.l reads it, and what touches it
			// (touching). Where it touches, the token runs over the
			// letters, digits, underscores and points after it, which
			// scan.l reads as part of the number or refuses as trailing
			// junk.
			j := i + 1
			for j < n && (isWordStart(script[j]) || isDigit(script[j]) || script[j] == '.') {
				j++
			}
			end, ok := numberEnd(script, i)
			touch := !ok || touches(script, end, true)
			if touch {
				end = max(end, j)
			}
			add(token{kind: tokOther, word: "0", start: i, end: end, touch: touch})
		default:
			add(token{kind: tokOther, word: string(c), start: i, end: i + 1, unread: !isPunctuation(c)})
		}
	}
	return tokens
}

// statement is one statement of a script with its tokens.
type statement struct {
	engine.Statement
	tokens []token
}

func isWord(t token, w string) bool  { return t.kind == tokWord && t.word == w }
func isOther(t token, w string) bool { return t.kind == tokOther && t.word == w }

// routine reports whether the tokens begin CREATE [OR REPLACE] FUNCTION or
// PROCEDURE: the only statements whose text may hold a body written between
// BEGIN ATOMIC and END ("CREATE FUNCTION", "CREATE PROCEDURE").
func routine(tokens []token) bool {
	i := 1
	if len(tokens) < 2 || !isWord(tokens[0], "CREATE") {
		return false
	}
	if isWord(tokens[1], "OR") {
		if len(tokens) < 4 || !isWord(tokens[2], "REPLACE") {
			return false
		}
		i = 3
	}
	return isWord(tokens[i], "FUNCTION") || isWord(tokens[i], "PROCEDURE")
}

// body follows a routine's BEGIN ATOMIC ... END through the tokens of one
// statement. BEGIN ATOMIC counts only outside parentheses and not as a name
// (after a point or AS). The body ends at the first END, outside parentheses,
// that follows a semicolon or ATOMIC itself: the grammar's
// routine_body_stmt_list is a list of statements each ended by a semicolon, so
// the END of a CASE expression, or END written as a column label, never
// stands there.
type body struct {
	routine bool // the statement is a CREATE FUNCTION or PROCEDURE
	parens  int
	inside  bool
	done    bool // a body has been opened and closed
}

// step takes token i of a statement's tokens.
func (b *body) step(tokens []token, i int) {
	t := tokens[i]
	if t.kind == tokOther {
		switch t.word {
		case "(":
			b.parens++
		case ")":
			if b.parens > 0 {
				b.parens--
			}
		}
		return
	}
	if t.kind != tokWord || b.parens > 0 || !b.routine {
		return
	}
	switch {
	case !b.inside && !b.done && t.word == "ATOMIC" && i >= 1 && isWord(tokens[i-1], "BEGIN") &&
		!(i >= 2 && (isOther(tokens[i-2], ".") || isWord(tokens[i-2], "AS"))):
		b.inside = true
	case b.inside && t.word == "END" && (isOther(tokens[i-1], ";") || isWord(tokens[i-1], "ATOMIC")):
		b.inside = false
		b.done = true
	}
}

// statements cuts a script into statements at the semicolons that end them. A
// semicolon inside parentheses, or inside a routine's BEGIN ATOMIC body, does
// not end a statement.
func statements(script string, r reading) []statement {
	tokens := lex(script, r.backslashes)
	var out []statement
	start := 0
	flush := func(end int) {
		if end > start {
			ts := tokens[start:end]
			text := script[ts[0].start:ts[len(ts)-1].end]
			out = append(out, statement{
				Statement: engine.Statement{Text: text, Offset: ts[0].start, Effect: classify(text, ts, r)},
				tokens:    ts,
			})
		}
		start = end + 1
	}
	var b body
	for i, t := range tokens {
		if i == start {
			b = body{}
		}
		if i == start+2 || i == start+4 {
			// CREATE FUNCTION or CREATE OR REPLACE FUNCTION is known
			// from the first tokens.
			b.routine = b.routine || routine(tokens[start:i])
		}
		if isOther(t, ";") && b.parens == 0 && !b.inside {
			flush(i)
			continue
		}
		b.step(tokens[start:], i-start)
	}
	flush(len(tokens))
	return out
}

func split(script string, r reading) []engine.Statement {
	sts := statements(script, r)
	out := make([]engine.Statement, len(sts))
	for i, st := range sts {
		out[i] = st.Statement
	}
	return out
}

// classify says what one statement does, from its words. See the top of the
// file: doubt is always EffectUnknown.
func classify(text string, tokens []token, r reading) engine.Effect {
	if r.foreign || len(tokens) == 0 || (tokens[0].kind != tokWord && !isOther(tokens[0], "(")) ||
		!utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return engine.EffectUnknown
	}
	for _, t := range tokens {
		if t.open || t.touch || t.unread {
			return engine.EffectUnknown
		}
	}
	if !semicolonsAllowed(tokens) {
		return engine.EffectUnknown
	}
	e := calls(tokens, words(tokens))
	switch e {
	case engine.EffectWrite, engine.EffectStructure, engine.EffectDestructive:
		if systemObjects(tokens) {
			return engine.EffectUnknown
		}
	}
	if e == engine.EffectStructure && changesRights(view(tokens)) {
		return engine.EffectUnknown
	}
	return e
}

// changesRights reports whether a change of structure changes who may see or
// change rows, or whose rights a definition runs with: the sixth review's C,
// decided on 4 December 2026 to ask as every GRANT and REVOKE does (the
// reviewer's CREATE POLICY ... TO PUBLIC USING (true) and ALTER TABLE ...
// DISABLE ROW LEVEL SECURITY let another role see rows it could not see
// before, without a question). From the documentation of PostgreSQL 17:
//   - CREATE POLICY and ALTER POLICY ("CREATE POLICY", "Row Security
//     Policies");
//   - ALTER TABLE ... ENABLE, DISABLE, FORCE or NO FORCE ROW LEVEL SECURITY,
//     and ENABLE or DISABLE [REPLICA | ALWAYS] TRIGGER or RULE in every form
//     ("ALTER TABLE"): any ENABLE, DISABLE or FORCE in an ALTER TABLE or
//     ALTER FOREIGN TABLE;
//   - OWNER TO in any ALTER, of any kind of object: the owner holds every
//     right on the object and may grant them, and a view runs with its
//     owner's rights ("ALTER ... OWNER TO", "Privileges"); and CREATE SCHEMA
//     ... AUTHORIZATION, which names the owner of the schema made;
//   - SECURITY DEFINER, [EXTERNAL] SECURITY DEFINER, in CREATE or ALTER of a
//     function, procedure or routine: it runs with its owner's rights
//     ("CREATE FUNCTION");
//   - the options security_barrier and security_invoker of a view, in CREATE
//     VIEW ... WITH (...), and in ALTER VIEW or ALTER TABLE ... SET (...) or
//     RESET (...) ("CREATE VIEW", "Rules and Privileges").
//
// ALTER DEFAULT PRIVILEGES asks already, as GRANT does.
func changesRights(v view) bool {
	first := v.word(0)
	if first != "CREATE" && first != "ALTER" {
		return false
	}
	if v.word(1) == "POLICY" {
		return true
	}
	table := first == "ALTER" && (v.word(1) == "TABLE" || (v.word(1) == "FOREIGN" && v.word(2) == "TABLE"))
	for i, t := range v {
		if t.kind != tokWord {
			continue
		}
		switch t.word {
		case "ENABLE", "DISABLE", "FORCE":
			if table {
				return true
			}
		case "OWNER":
			if first == "ALTER" && v.word(i+1) == "TO" {
				return true
			}
		case "AUTHORIZATION":
			if first == "CREATE" && v.word(1) == "SCHEMA" {
				return true
			}
		case "DEFINER":
			if v.word(i-1) == "SECURITY" {
				return true
			}
		case "SECURITY_BARRIER", "SECURITY_INVOKER":
			return true
		}
	}
	for _, t := range v {
		if t.kind == tokQuoted || t.unicode {
			// A quoted option name ("security_invoker"), or one whose
			// escapes this file does not read.
			if name := unquotedName(t); t.unicode || name == "security_barrier" || name == "security_invoker" {
				return true
			}
		}
	}
	return false
}

// semicolonsAllowed reports whether every semicolon of a statement stands
// where it ends nothing: inside the BEGIN ATOMIC body of a CREATE FUNCTION or
// PROCEDURE, or inside the parentheses of CREATE RULE's list of commands
// ("CREATE RULE"). Anywhere else a semicolon means that the text was read
// differently from the server, and the class cannot be told.
func semicolonsAllowed(tokens []token) bool {
	b := body{routine: routine(tokens)}
	rule := isWord(tokens[0], "CREATE") && len(tokens) > 1 &&
		(isWord(tokens[1], "RULE") || (len(tokens) > 3 && isWord(tokens[1], "OR") && isWord(tokens[3], "RULE")))
	for i, t := range tokens {
		if isOther(t, ";") && !b.inside && !(rule && b.parens > 0) {
			return false
		}
		b.step(tokens, i)
	}
	return !b.inside
}

// acting lists functions, built in or of the extensions the engine ships, that
// act when they are called.
//
// The rule, since the third review's H1: every function, of the core or of
// any extension the engine ships, that runs a query or SQL text given in an
// argument is unknown, whether or not it runs that text read-only. A
// read-only run is the server's promise, not this file's reading, and a
// function the query calls can still act: crosstab ran
// SELECT * FROM crosstab('SELECT lo_unlink(424242)::text, 1::text, 1::text') AS c(a text, b text)
// and removed the large object (the third review, checked on the lab's
// 17.12). The functions of this rule here: query_to_xml and its relatives,
// cursor_to_xml (it fetches from a cursor, whose query the server runs then),
// ts_stat, ts_rewrite (its second form), xpath_table, connectby, every
// crosstab (by the prefix in actingCall: crosstab, crosstab2, crosstab3,
// crosstab4 and the crosstab_hash that a person wraps around the library's
// symbol, appendix F "tablefunc"), every dblink function (by prefix), and
// pg_cron's and pg_background's.
//
// A statement
// that calls one is not a read: one that ends, stops or signals sessions,
// removes or changes large objects, writes or removes files, changes
// replication state, resets statistics, changes the server's state, or runs a
// query given as text is unknown; one that takes a sequence's next value, makes
// a large object or sends a notification is a write; one that changes the
// connection's settings or locks is a session statement. From the
// documentation, chapter "Functions and Operators": "System Administration
// Functions" (signaling, backup control, recovery control, replication
// management, index maintenance, configuration settings, advisory locks),
// "Sequence Manipulation Functions", "XML Functions" (mapping tables to XML),
// "Text Search Functions" (ts_stat, and ts_rewrite, whose second form runs a
// query given as text: the second review's H1 removed a large object through
// it, checked on the lab's 17.12); "Server-Side Functions" of "Large Objects";
// "Statistics Functions" of "Monitoring Database Activity"; "NOTIFY"; "Random
// Functions" (setseed); and the extensions dblink, pg_stat_statements,
// pg_cron and pg_background, the last two of which run a statement given as
// text (later, or in another session). PostgreSQL 17 no longer ships
// adminpack (release notes of 17, "Remove adminpack contrib extension"); its
// file functions (pg_file_write, pg_file_rename, pg_file_unlink, pg_file_sync)
// stay on the list for a database that still carries them from an older
// release.
//
// Checked on the lab's 17.12 on 4 December 2026 against every volatile
// function of pg_catalog (pg_proc.provolatile = 'v', 184 names without the
// pg_stat_get_ and binary_upgrade_ families): the others only read, wait,
// return random values, are reached only from inside the server (handlers,
// with arguments of type internal), or need the superuser for a step of
// initdb or of an upgrade. Reading a file of the server through a built-in
// function the server lets the person call (pg_read_file,
// pg_read_binary_file, pg_ls_dir, pg_stat_file: for a superuser, a member of
// pg_read_server_files, or a role granted EXECUTE on it; "Generic File Access
// Functions") is classed a read, on purpose: it reads and changes nothing,
// with the person's own rights, and the server decides whether they may (the
// sixth review's D).
//
// Checked on the lab's 17.12 on 4 December 2026 against every extension its
// packages offer (pg_available_extensions: 45, plpgsql included), each
// installed in a private throwaway cluster: 1108 functions, 172 of them
// volatile. Every function that takes text which could be a query, a command
// or a path, or that could change data, a file, another session or the
// server's state, was called (46 calls):
//   - xpath_table (xml2) runs a query it builds from its arguments: a DELETE
//     written into its condition removed every row of another table (found
//     when the second fix round was judged). Unknown.
//   - crosstab and connectby (tablefunc) run their query read-only: the same
//     trick ends in "DELETE is not allowed in a non-volatile function". This
//     record first classed them reads; the third review's H1 showed that a
//     function the query calls still acts (above). Unknown, by the rule.
//   - isn_weak (isn) with an argument sets the session's weak mode of the
//     isn types (appendix F "isn"). Session.
//   - xslt_process (xml2) refused a stylesheet that writes a file (exsl:document;
//     "failed to apply stylesheet", no file written). A read.
//   - heap_force_kill and heap_force_freeze (pg_surgery) removed and changed a
//     row; pg_truncate_visibility_map (pg_visibility), pg_buffercache_evict
//     (pg_buffercache), pg_prewarm, autoprewarm_start_worker and
//     autoprewarm_dump_now (pg_prewarm; the last wrote autoprewarm.blocks)
//     change the server's state. Unknown.
//   - set_limit (pg_trgm) sets the session's pg_trgm.similarity_threshold;
//     postgres_fdw_disconnect and postgres_fdw_disconnect_all close this
//     session's own connections to foreign servers (its remote backend
//     ended). Session.
//   - dblink and its relatives run statements in another database
//     (dblink_exec deleted rows): actingCall.
//   - The trigger functions of autoinc, insert_username, moddatetime, refint,
//     tcn and lo refuse a direct call ("not fired by trigger manager").
//   - The others only read (amcheck, pageinspect, pgstattuple, pgrowlocks,
//     pg_visibility, pg_freespacemap, pg_walinspect, pg_buffercache's views,
//     pg_stat_statements' view, sslinfo, postgres_fdw_get_connections) or
//     compute (pgcrypto, uuid-ossp, hstore, pg_trgm, fuzzystrmatch, citext,
//     ltree, cube, seg, isn, intarray, intagg, earthdistance, unaccent,
//     tablefunc's normal_rand, the dictionaries, bloom, btree_gin, btree_gist,
//     the tablesample methods).
//
// A function of this list written into a definition (a domain's CHECK, a
// view, a materialized view, a column's DEFAULT, a rule's commands, a
// trigger's WHEN) is looked at once, when the statement that makes the
// definition runs: calls reads every word of that statement, and a function
// of class unknown makes it ask then. A write or session function leaves a
// structure statement as it is, without a window. A later statement that
// only uses the definition (a SELECT from the view, an INSERT that fills the
// default, a REFRESH) names no acting function and is classed by its own
// words; the definition's call runs then without a question. The body of a
// function given as a dollar-quoted or plain string is one string to this
// file and is not read at all.
//
// The limit: a function of an extension that is not in the lab's packages,
// like a function the person wrote, can act from inside a statement this file
// classes a read, and nothing in the text tells. Only the functions named here
// and in actingCall are known.
var acting = map[string]engine.Effect{
	"xpath_table":                            engine.EffectUnknown,
	"connectby":                              engine.EffectUnknown,
	"isn_weak":                               engine.EffectSession,
	"heap_force_kill":                        engine.EffectUnknown,
	"heap_force_freeze":                      engine.EffectUnknown,
	"pg_truncate_visibility_map":             engine.EffectUnknown,
	"pg_buffercache_evict":                   engine.EffectUnknown,
	"pg_prewarm":                             engine.EffectUnknown,
	"autoprewarm_start_worker":               engine.EffectUnknown,
	"autoprewarm_dump_now":                   engine.EffectUnknown,
	"set_limit":                              engine.EffectSession,
	"postgres_fdw_disconnect":                engine.EffectSession,
	"postgres_fdw_disconnect_all":            engine.EffectSession,
	"ts_rewrite":                             engine.EffectUnknown,
	"pg_stop_making_pinned_objects":          engine.EffectUnknown,
	"schedule":                               engine.EffectUnknown,
	"schedule_in_database":                   engine.EffectUnknown,
	"alter_job":                              engine.EffectUnknown,
	"pg_background_launch":                   engine.EffectUnknown,
	"setseed":                                engine.EffectSession,
	"pg_cancel_backend":                      engine.EffectUnknown,
	"pg_terminate_backend":                   engine.EffectUnknown,
	"pg_reload_conf":                         engine.EffectUnknown,
	"pg_rotate_logfile":                      engine.EffectUnknown,
	"pg_log_backend_memory_contexts":         engine.EffectUnknown,
	"pg_create_restore_point":                engine.EffectUnknown,
	"pg_backup_start":                        engine.EffectUnknown,
	"pg_backup_stop":                         engine.EffectUnknown,
	"pg_switch_wal":                          engine.EffectUnknown,
	"pg_log_standby_snapshot":                engine.EffectUnknown,
	"pg_promote":                             engine.EffectUnknown,
	"pg_wal_replay_pause":                    engine.EffectUnknown,
	"pg_wal_replay_resume":                   engine.EffectUnknown,
	"pg_create_physical_replication_slot":    engine.EffectUnknown,
	"pg_create_logical_replication_slot":     engine.EffectUnknown,
	"pg_drop_replication_slot":               engine.EffectUnknown,
	"pg_copy_physical_replication_slot":      engine.EffectUnknown,
	"pg_copy_logical_replication_slot":       engine.EffectUnknown,
	"pg_replication_slot_advance":            engine.EffectUnknown,
	"pg_logical_slot_get_changes":            engine.EffectUnknown,
	"pg_logical_slot_get_binary_changes":     engine.EffectUnknown,
	"pg_logical_emit_message":                engine.EffectUnknown,
	"pg_sync_replication_slots":              engine.EffectUnknown,
	"pg_replication_origin_create":           engine.EffectUnknown,
	"pg_replication_origin_drop":             engine.EffectUnknown,
	"pg_replication_origin_session_setup":    engine.EffectUnknown,
	"pg_replication_origin_session_reset":    engine.EffectUnknown,
	"pg_replication_origin_xact_setup":       engine.EffectUnknown,
	"pg_replication_origin_xact_reset":       engine.EffectUnknown,
	"pg_replication_origin_advance":          engine.EffectUnknown,
	"brin_summarize_new_values":              engine.EffectUnknown,
	"brin_summarize_range":                   engine.EffectUnknown,
	"brin_desummarize_range":                 engine.EffectUnknown,
	"gin_clean_pending_list":                 engine.EffectUnknown,
	"pg_import_system_collations":            engine.EffectUnknown,
	"pg_stat_reset":                          engine.EffectUnknown,
	"pg_stat_reset_shared":                   engine.EffectUnknown,
	"pg_stat_reset_single_table_counters":    engine.EffectUnknown,
	"pg_stat_reset_single_function_counters": engine.EffectUnknown,
	"pg_stat_reset_slru":                     engine.EffectUnknown,
	"pg_stat_reset_replication_slot":         engine.EffectUnknown,
	"pg_stat_reset_subscription_stats":       engine.EffectUnknown,
	"pg_stat_statements_reset":               engine.EffectUnknown,
	// PostgreSQL 18, "Statistics Manipulation Functions" (chapter
	// "System Administration Functions"): pg_restore_relation_stats and
	// pg_restore_attribute_stats write a relation's or a column's planner
	// statistics (pg_class, pg_statistic), pg_clear_relation_stats and
	// pg_clear_attribute_stats set them back or remove them; and
	// "Statistics Functions" of "Monitoring Database Activity":
	// pg_stat_reset_backend_stats resets one backend's counters.
	"pg_restore_relation_stats":        engine.EffectUnknown,
	"pg_clear_relation_stats":          engine.EffectUnknown,
	"pg_restore_attribute_stats":       engine.EffectUnknown,
	"pg_clear_attribute_stats":         engine.EffectUnknown,
	"pg_stat_reset_backend_stats":      engine.EffectUnknown,
	"lo_unlink":                        engine.EffectUnknown,
	"lo_put":                           engine.EffectUnknown,
	"lo_truncate":                      engine.EffectUnknown,
	"lo_truncate64":                    engine.EffectUnknown,
	"lowrite":                          engine.EffectUnknown,
	"lo_export":                        engine.EffectUnknown,
	"pg_file_write":                    engine.EffectUnknown,
	"pg_file_rename":                   engine.EffectUnknown,
	"pg_file_unlink":                   engine.EffectUnknown,
	"pg_file_sync":                     engine.EffectUnknown,
	"query_to_xml":                     engine.EffectUnknown,
	"query_to_xmlschema":               engine.EffectUnknown,
	"query_to_xml_and_xmlschema":       engine.EffectUnknown,
	"cursor_to_xml":                    engine.EffectUnknown,
	"ts_stat":                          engine.EffectUnknown,
	"nextval":                          engine.EffectWrite,
	"setval":                           engine.EffectWrite,
	"lo_create":                        engine.EffectWrite,
	"lo_creat":                         engine.EffectWrite,
	"lo_from_bytea":                    engine.EffectWrite,
	"lo_import":                        engine.EffectWrite,
	"pg_notify":                        engine.EffectWrite,
	"set_config":                       engine.EffectSession,
	"pg_advisory_lock":                 engine.EffectSession,
	"pg_advisory_lock_shared":          engine.EffectSession,
	"pg_advisory_unlock":               engine.EffectSession,
	"pg_advisory_unlock_shared":        engine.EffectSession,
	"pg_advisory_unlock_all":           engine.EffectSession,
	"pg_advisory_xact_lock":            engine.EffectSession,
	"pg_advisory_xact_lock_shared":     engine.EffectSession,
	"pg_try_advisory_lock":             engine.EffectSession,
	"pg_try_advisory_lock_shared":      engine.EffectSession,
	"pg_try_advisory_xact_lock":        engine.EffectSession,
	"pg_try_advisory_xact_lock_shared": engine.EffectSession,
}

// actingPrefixes start the names of families of functions that run text as
// SQL: dblink and its relatives run statements in another database (appendix
// F "dblink"); crosstab and its numbered and hashed forms run their query
// (appendix F "tablefunc"). Every name with one of them is unknown.
var actingPrefixes = []string{"dblink", "crosstab"}

// actingCall returns what calling the function named by token t does, if it
// is one of the acting list: a name, plain or quoted, followed by "(". Case is
// ignored, which may only ask more. A U&"" name may spell any name with
// escapes and is taken as unknown.
func actingCall(t token) (engine.Effect, bool) {
	var name string
	switch {
	case t.kind == tokWord:
		name = strings.ToLower(t.word)
	case t.kind == tokQuoted && t.unicode:
		return engine.EffectUnknown, true
	case t.kind == tokQuoted && len(t.word) >= 2:
		name = strings.ToLower(strings.ReplaceAll(t.word[1:len(t.word)-1], `""`, `"`))
	default:
		return 0, false
	}
	for _, p := range actingPrefixes {
		if strings.HasPrefix(name, p) {
			return engine.EffectUnknown, true
		}
	}
	e, ok := acting[name]
	return e, ok
}

// calls lowers a statement's class by the acting functions it calls. Unknown
// and destructive statements are asked about already.
func calls(tokens []token, e engine.Effect) engine.Effect {
	if e == engine.EffectUnknown || e == engine.EffectDestructive {
		return e
	}
	for i := 0; i+1 < len(tokens); i++ {
		if !isOther(tokens[i+1], "(") {
			continue
		}
		act, ok := actingCall(tokens[i])
		if !ok {
			continue
		}
		if !tokens[i].unicode && unquotedName(tokens[i]) == "set_config" {
			act = setConfig(tokens, i)
		}
		switch {
		case act == engine.EffectUnknown:
			return engine.EffectUnknown
		case e == engine.EffectRead:
			e = act
		case e == engine.EffectSession && act == engine.EffectWrite:
			e = act
		}
	}
	return e
}
