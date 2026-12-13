package postgres

import (
	"bufio"
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file reads an import file before anything of it runs, as psql will
// read it, and refuses what an import must not do (engine.Transfers.Inspect).
//
// The reading follows psql's own lexer (src/fe_utils/psqlscan.l of
// PostgreSQL 17, with "psql", "Meta-Commands" and "SQL Interpolation", and
// "Lexical Structure" of the documentation): where a statement ends (a
// semicolon outside quotes, comments and parentheses, and outside a BEGIN ...
// END block of CREATE FUNCTION or PROCEDURE, by psql's own rule), single and
// double quotes, E'' strings, dollar quotes, nested block comments, line
// comments, a backslash outside quotes (a meta-command of psql's), a colon
// before a name (a psql variable), and the rows that follow COPY ... FROM
// stdin up to the line "\.". Strings are read with standard_conforming_strings
// on, which the import sets at the connection's start (Import).
//
// The clients admitted are psql 17 and 18, and 16 against a server of 16 or
// older (transfer.go). Their lexers, and the servers' (src/backend/parser/
// scan.l), differ in two places where this reading is concerned, both of the
// vertical tab (the byte 0x0B):
//   - From 17 on it is whitespace (space [ \t\n\r\f\v], non_newline_space
//     [ \t\f\v]), while 16 and older do not count it as whitespace at all
//     (space [ \t\n\r\f], horiz_space [ \t\f]), so that it is a character of
//     the statement there (psql's psqlscan.l and the server's scan.l alike). A
//     vertical tab outside quoted content and comments is therefore refused
//     wherever it stands (vtabRefused).
//   - From 17 on the server reads the escape \v in an E'' string as a
//     vertical tab (scan.l, unescape_single_char: "case 'v': return '\v';",
//     line 1420 of 17's and 1412 of 18's), while 16 and older read it as the
//     letter v (the same function of 13 to 16 has no case for it and returns
//     the byte as it is). psql does not read escapes at all (psqlscan.l,
//     xeescape [\\][^0-7], the same in 16, 17 and 18), so this is the server's
//     difference only. A statement with \v in an E'' string is refused
//     (vtabEscapeRefused), so that no value the classes compare is read as
//     one of the two.
// Every file that is not refused reads alike under both rule sets.
//
// Each statement is classed by inspectclass.go: plain only in one of the
// shapes pg_dump writes, held by a closed grammar; counted as code or as
// unknown when its leading words are allowed but its shape is not; refused
// otherwise, and wherever it could change how the rest of the file is read.
// psql's restricted mode, the time limit and the transaction the import gives
// (Import), and the check of the user's rights (rights.go) stand beside it.

// The bounds of one statement as the inspection keeps it.
const (
	// maxTokens is the most tokens of one statement kept for its class; a
	// longer statement is classed by its first maxTokens (INSERT, COPY,
	// CREATE ...), and refused where its class needs more.
	maxTokens = 4096
	// maxTokenText is the most of a string, a quoted name or a word kept.
	maxTokenText = 256
	// maxExcerpt is the most of a statement's start kept for its refusal.
	maxExcerpt = 2 * engine.RefusalExcerpt
	// maxTag is the longest dollar-quote tag read.
	maxTag = 1024
	// maxLine is the longest line read; a longer one refuses the file. psql
	// itself has no bound of its own below its buffer's: it reads a line in
	// pieces of 1024 bytes into one growing buffer (src/bin/psql/input.c,
	// gets_fromFile, PostgreSQL 17), which gives up near 2 GiB
	// (src/interfaces/libpq/pqexpbuffer.c, enlargePQExpBuffer: needed >=
	// INT_MAX - len), and a statement it sends is bounded by the server's
	// message limit of 1 GiB. A bound far below both keeps the client from
	// reading a line otherwise than this reading does where its buffer
	// breaks; pg_dump's longest lines are a COPY row or an INSERT of one
	// row, each bounded by the server's own 1 GiB value limit, and a file
	// whose rows pass 64 MiB is not one this tool runs.
	maxLine = 64 << 20
)

// pgDumpTimeLines are the lines pg_dump writes at its file's start that lift
// the time limits of the session (pg_dump 17: statement_timeout, lock_timeout,
// idle_in_transaction_session_timeout, and transaction_timeout since 17). The
// import gives those limits from outside (Import), and a statement that names
// one is refused (timeoutSettings); these lines, written exactly so outside a
// statement, are fed blank instead.
var pgDumpTimeLines = map[string]bool{
	"SET statement_timeout = 0;": true, "SET lock_timeout = 0;": true,
	"SET idle_in_transaction_session_timeout = 0;": true, "SET transaction_timeout = 0;": true,
}

type fileTokenKind int

const (
	tWord   fileTokenKind = iota + 1 // an unquoted name or key word, upper case
	tQuoted                          // a double-quoted name, as written inside
	tString                          // a string constant's content
	tNumber
	tDollar // a dollar-quoted string
	tParam  // $1
	tPunct
)

type fileToken struct {
	kind fileTokenKind
	text string
	cut  bool // the text was longer than maxTokenText
}

// fileStatement is one statement as psql sends it.
type fileStatement struct {
	line   int64
	tokens []fileToken
	more   bool  // more than maxTokens tokens
	pieces []int // the index of each semicolon inside the statement
	// sepParen is the depth of parentheses at each of pieces; beginAt the
	// index of each BEGIN psql counts as opening a block (trackBegin).
	sepParen []int
	beginAt  []int
	// ins follows an INSERT's shape (insertShape), when the statement is one.
	ins *insertShape
	// settingsView, timeout and reading say that the statement names
	// pg_settings, a time-out setting (timeoutSettings) or a setting that
	// changes how the file is read (readingSettings), as a word or a quoted
	// name, wherever it stands.
	settingsView, timeout, reading bool
	excerpt                        []byte
	// badLanguage says that LANGUAGE names a language whose functions run
	// outside the server's guard (badLanguage), wherever it stands.
	badLanguage bool
	// rights says that GRANT or REVOKE, both reserved words, stand
	// somewhere in the statement (CREATE SCHEMA may hold a GRANT).
	rights bool
	// owner and definer say that the statement hands an object to another
	// role, or makes a function that runs with its owner's rights
	// (ownerOrDefiner); last holds the two tokens added last, the nearest
	// first.
	owner, definer bool
	last           [2]fileToken
	// danger is the first name of a function that reaches outside the
	// database, wherever it stands outside a string.
	danger string
	// refusal is a refusal found while reading (a meta-command, a variable).
	refusal *engine.Refusal
}

// inspector reads one file.
type inspector struct {
	r    *bufio.Reader
	line int64
	// atLineStart is true before the first byte of a line.
	atLineStart bool
	out         engine.Inspection
	kinds       map[string]int64
	cur         *fileStatement
	// psql's own state for where a statement ends (psqlscan.l).
	parenDepth      int
	beginDepth      int
	identifierCount int
	identifiers     [4]byte
	// pending holds a multi-byte character being checked as UTF-8.
	pending []byte
	badText bool
	// lineLen counts the bytes of the current line; longLine says that a
	// line passed maxLine.
	lineLen  int64
	longLine bool
	err      error
	ctx      context.Context
	count    int64
	// afterCopy says that the rows of a COPY ended and no statement has
	// begun since.
	afterCopy bool
	// pathEmpty says that the file has emptied the search path (pathFirst).
	pathEmpty bool
	// seen, when set, is given each statement as psql sends it, before it
	// is classed: the differential test of the readings compares them with
	// what psql sent.
	seen func(st *fileStatement)
}

func inspect(ctx context.Context, file io.Reader) (engine.Inspection, error) {
	return inspectSeeing(ctx, file, nil)
}

// inspectSeeing is inspect, giving seen each statement as psql sends it.
func inspectSeeing(ctx context.Context, file io.Reader, seen func(st *fileStatement)) (engine.Inspection, error) {
	in := &inspector{r: bufio.NewReaderSize(file, 256<<10), line: 1, atLineStart: true, kinds: make(map[string]int64), ctx: ctx, seen: seen}
	if err := in.run(); err != nil {
		return engine.Inspection{}, err
	}
	in.finishKinds()
	return in.out, nil
}

var errStop = errors.New("stop")

// next reads one byte, keeping the line count and checking the text: valid
// UTF-8 and no NUL byte.
func (in *inspector) next() (byte, bool) {
	c, err := in.r.ReadByte()
	if err != nil {
		if !errors.Is(err, io.EOF) {
			in.err = err
		}
		return 0, false
	}
	in.count++
	if in.count&0xffff == 0 {
		if err := in.ctx.Err(); err != nil {
			in.err = err
			return 0, false
		}
	}
	in.checkText(c)
	if c == '\n' {
		in.line++
		in.atLineStart = true
		in.lineLen = 0
	} else {
		in.atLineStart = false
		in.lineLen++
		if in.lineLen > maxLine && !in.longLine {
			in.longLine = true
			in.refuse(engine.Refusal{Line: in.line, Rule: engine.RefuseUnknown, Reason: "postgresql.transfer.refuse.line"})
		}
	}
	return c, true
}

// timeLine feeds blank a line of pgDumpTimeLines that starts here, outside a
// statement, and reports whether it did. c is the line's first byte, read.
func (in *inspector) timeLine(c byte) bool {
	if c != 'S' || len(in.out.Blank) >= engine.MaxBlankLines {
		return false
	}
	p := in.peek(64)
	end := -1
	for i, b := range p {
		if b == '\n' {
			end = i
			break
		}
	}
	if end < 0 && len(p) < 64 {
		end = len(p)
	}
	if end < 0 || !pgDumpTimeLines["S"+string(p[:end])] {
		return false
	}
	for range end {
		in.next()
	}
	in.out.Blank = append(in.out.Blank, in.line)
	return true
}

func (in *inspector) peek(n int) []byte {
	b, _ := in.r.Peek(n)
	return b
}

// checkText refuses, once, a file that is not UTF-8 or that holds a NUL byte:
// the server would read it otherwise than the inspection.
func (in *inspector) checkText(c byte) {
	switch {
	case len(in.pending) == 0 && c < 0x80:
		if c == 0 {
			in.textRefusal()
		}
		return
	}
	in.pending = append(in.pending, c)
	if !utf8.FullRune(in.pending) && len(in.pending) < utf8.UTFMax {
		return
	}
	if r, n := utf8.DecodeRune(in.pending); r == utf8.RuneError || n != len(in.pending) {
		in.textRefusal()
	}
	in.pending = in.pending[:0]
}

func (in *inspector) textRefusal() {
	if in.badText {
		return
	}
	in.badText = true
	in.refuse(engine.Refusal{Line: in.line, Rule: engine.RefuseEncoding, Reason: "postgresql.transfer.refuse.text"})
}

func (in *inspector) refuse(r engine.Refusal) {
	if len(in.out.Refusals) >= engine.MaxRefusals {
		in.out.RefusalsCut = true
		return
	}
	in.out.Refusals = append(in.out.Refusals, r)
}

// start begins a statement at the current byte, unless one has begun.
func (in *inspector) start() *fileStatement {
	if in.cur == nil {
		in.cur = &fileStatement{line: in.line}
	}
	return in.cur
}

func (in *inspector) keep(c byte) {
	if in.cur != nil && len(in.cur.excerpt) < maxExcerpt {
		if c < ' ' {
			c = ' '
		}
		in.cur.excerpt = append(in.cur.excerpt, c)
	}
}

func (in *inspector) add(t fileToken) {
	st := in.start()
	if len(t.text) > maxTokenText {
		t.text, t.cut = t.text[:maxTokenText], true
	}
	// Names that reach outside the database, wherever they stand.
	name := ""
	switch t.kind {
	case tWord:
		name = strings.ToLower(t.text)
	case tQuoted:
		name = t.text
	}
	if name != "" && st.danger == "" && dangerous[name] {
		st.danger = name
	}
	if t.kind == tPunct && t.text == "(" && st.danger == "" {
		if prev := st.last[0]; prev.kind == tWord || prev.kind == tQuoted {
			if n := prev.text; runsText(n, prev.kind == tWord) {
				st.danger = strings.ToLower(n)
			}
		}
	}
	switch {
	case name == "pg_settings":
		st.settingsView = true
	case timeoutSettings[name]:
		st.timeout = true
	case readingSettings[name]:
		st.reading = true
	}
	if st.ins != nil {
		st.ins.feed(t)
	} else if len(st.tokens) == 0 && t.kind == tWord && t.text == "INSERT" {
		st.ins = &insertShape{}
	}
	if t.kind == tWord && (t.text == "GRANT" || t.text == "REVOKE") {
		st.rights = true
	}
	ownerOrDefiner(st, t)
	st.last = [2]fileToken{t, st.last[0]}
	if n := len(st.tokens); n > 0 {
		if prev := st.tokens[n-1]; prev.kind == tWord && prev.text == "LANGUAGE" && (t.kind == tWord || t.kind == tString || t.kind == tQuoted) &&
			badLanguage(strings.ToLower(t.text)) {
			st.badLanguage = true
		}
	}
	if len(st.tokens) >= maxTokens {
		st.more = true
		// The last token is kept current, for LANGUAGE above.
		st.tokens[len(st.tokens)-1] = t
		return
	}
	st.tokens = append(st.tokens, t)
}

func isIdentStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x80
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || c >= '0' && c <= '9' || c == '$'
}

// vtabRefused is the reason a vertical tab outside quoted content and
// comments is refused: whitespace for psql and the server from 17 on, a
// character of the statement for 16 and older (see the file's head).
const vtabRefused engine.Text = "postgresql.transfer.refuse.vertical_tab"

// vtabEscapeRefused is the reason an E” string with the escape \v is
// refused: a vertical tab for the server from 17 on, the letter v for 16 and
// older (see the file's head).
const vtabEscapeRefused engine.Text = "postgresql.transfer.refuse.vertical_tab_escape"

func fileSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// run reads the whole file.
func (in *inspector) run() error {
	for {
		lineStart := in.atLineStart
		c, ok := in.next()
		if !ok {
			break
		}
		if c == '\v' {
			in.statementRefusal(engine.RefuseUnknown, vtabRefused)
			in.keep(' ')
			continue
		}
		if fileSpace(c) {
			if in.cur != nil {
				in.keep(' ')
			}
			continue
		}
		if in.cur == nil {
			// Comments before a statement start none (psqlscan.l keeps no
			// whitespace or comment before a statement's first token).
			switch {
			case c == '-' && string(in.peek(1)) == "-":
				in.skipLine()
				continue
			case c == '/' && string(in.peek(1)) == "*":
				in.next()
				in.blockComment()
				continue
			}
		}
		if c == '\\' && lineStart && in.cur == nil {
			in.metaLine()
			continue
		}
		if lineStart && in.cur == nil && in.timeLine(c) {
			continue
		}
		in.start()
		in.keep(c)
		if err := in.lex(c); err != nil {
			break
		}
	}
	if in.err != nil {
		return in.err
	}
	if in.cur != nil {
		// psql sends what is left at the end of the file as a statement.
		in.end(false)
	}
	return nil
}

// lex reads one token that starts with c, in a statement.
func (in *inspector) lex(c byte) error {
	switch {
	case c == '-' && string(in.peek(1)) == "-":
		in.next()
		in.skipLine()
	case c == '/' && string(in.peek(1)) == "*":
		in.next()
		in.blockComment()
	case c == '\'':
		in.add(fileToken{kind: tString, text: in.quoted('\'', false)})
	case c == '"':
		in.add(fileToken{kind: tQuoted, text: in.quoted('"', false)})
	case c == '$':
		in.dollar()
	case c == ':':
		in.colon()
	case c == '\\':
		// A meta-command of psql's in the middle of a statement.
		in.metaInStatement()
	case c == ';':
		if in.parenDepth == 0 && in.beginDepth == 0 {
			in.end(true)
			return nil
		}
		st := in.cur
		if !st.more {
			st.pieces = append(st.pieces, len(st.tokens))
			st.sepParen = append(st.sepParen, in.parenDepth)
		}
		in.add(fileToken{kind: tPunct, text: ";"})
	case c == '(':
		in.parenDepth++
		in.add(fileToken{kind: tPunct, text: "("})
	case c == ')':
		if in.parenDepth > 0 {
			in.parenDepth--
		}
		in.add(fileToken{kind: tPunct, text: ")"})
	case c >= '0' && c <= '9' || c == '.' && len(in.peek(1)) == 1 && in.peek(1)[0] >= '0' && in.peek(1)[0] <= '9':
		in.number(c)
	case isIdentStart(c):
		in.word(c)
	default:
		in.add(fileToken{kind: tPunct, text: string(c)})
	}
	return nil
}

// skipLine skips the rest of a line comment, up to a line feed or a carriage
// return, either of which ends it for psql and for the server alike
// (psqlscan.l and the server's scan.l: comment ("--"{non_newline}*), with
// non_newline [^\n\r]).
func (in *inspector) skipLine() {
	for {
		b := in.peek(1)
		if len(b) == 0 || b[0] == '\n' || b[0] == '\r' {
			return
		}
		in.next()
	}
}

// blockComment skips a block comment, which nests ("Lexical Structure",
// "Comments").
func (in *inspector) blockComment() {
	depth := 1
	for depth > 0 {
		c, ok := in.next()
		if !ok {
			in.statementRefusal(engine.RefuseUnknown, "postgresql.transfer.refuse.unended")
			return
		}
		switch {
		case c == '*' && string(in.peek(1)) == "/":
			in.next()
			depth--
		case c == '/' && string(in.peek(1)) == "*":
			in.next()
			depth++
		}
	}
}

// quoted reads a quoted string or name up to its closing quote; a quote
// written twice is one quote. escapes says that a backslash escapes the next
// byte (an E” string); the string's value is then its escapes read as the
// server reads them (decodeEscapes).
func (in *inspector) quoted(q byte, escapes bool) string {
	var b strings.Builder
	// What is kept: enough that a value longer than maxTokenText is known
	// to be (an escape takes at most ten bytes for one byte of its value).
	keep := maxTokenText + 1
	if escapes {
		keep = 10*(maxTokenText+1) + 10
	}
	value := func() string {
		if escapes {
			return decodeEscapes(b.String())
		}
		return b.String()
	}
	for {
		c, ok := in.next()
		if !ok {
			in.statementRefusal(engine.RefuseUnknown, "postgresql.transfer.refuse.unended")
			return value()
		}
		in.keep(c)
		switch {
		case escapes && c == '\\':
			if d, ok := in.next(); ok {
				in.keep(d)
				if d == 'v' {
					in.statementRefusal(engine.RefuseUnknown, vtabEscapeRefused)
				}
				if b.Len() < keep {
					b.WriteByte(c)
					b.WriteByte(d)
				}
			}
			continue
		case c == q:
			if p := in.peek(1); len(p) == 1 && p[0] == q {
				in.next()
				in.keep(q)
			} else if q == '\'' && in.continued(escapes) {
				continue
			} else {
				return value()
			}
		}
		if b.Len() < keep {
			b.WriteByte(c)
		}
	}
}

// continueWindow bounds how far past a string's closing quote the reading
// looks for the string's continuation.
const continueWindow = 64 << 10

// continued follows a string constant past its closing quote, which was just
// read, as psql's lexer does (psqlscan.l, the state xqs after the closing
// quote of a standard, E”, bit, hexadecimal or U&” string: {quotecontinue},
// whitespace with a line break and then a quote, continues the string in the
// same state; "String Constants": two string constants separated by
// whitespace with at least one newline are one). psql hands its lexer one
// line at a time without its line feed (src/bin/psql/mainloop.c), so for
// psql only a carriage return inside a line breaks it, and a quote that ends
// a line leaves the lexer in xqs for the next line, where the continuation
// must again stand inside that line. The server reads the line feeds psql
// added between the lines. When psql continues the string, the reading
// consumes the continuation and reports true: the string goes on in the
// same mode. When the server would continue a string with escapes (E”)
// that psql does not continue, the two read the rest of the text differently
// (\' is a quote inside the server's string and closes psql's next one), so
// the statement is refused; a string without escapes pairs its quotes alike
// either way. A continuation that cannot be told within continueWindow is
// refused the same way when the string has escapes.
func (in *inspector) continued(escapes bool) bool {
	b := in.peek(continueWindow)
	full := len(b) == continueWindow
	// psql's view: the rest of the line, or, after a quote that ends its
	// line, the next line that holds anything (an empty line changes
	// nothing of the lexer's state).
	offset := 0
	for offset < len(b) && b[offset] == '\n' {
		offset++
	}
	view := b[offset:]
	cut := indexByte(view, '\n')
	if cut >= 0 {
		view = view[:cut]
	}
	psqlEnd, psqlSure := continuation(view, cut >= 0 || !full)
	if psqlSure && psqlEnd > 0 {
		for range offset + psqlEnd {
			d, _ := in.next()
			in.keep(d)
		}
		return true
	}
	if !escapes {
		return false
	}
	serverEnd, serverSure := continuation(b, !full)
	if serverEnd > 0 || !serverSure || !psqlSure {
		in.statementRefusal(engine.RefuseUnknown, "postgresql.transfer.refuse.continued")
	}
	return false
}

func indexByte(b []byte, c byte) int {
	for i, d := range b {
		if d == c {
			return i
		}
	}
	return -1
}

// continuation matches, at the start of b, the whitespace with a line break
// and the quote that continue a string (quotecontinue
// {whitespace_with_newline}{quote}, the same in psqlscan.l and the server's
// scan.l of every admitted version). Before the line break the whitespace is
// non_newline_space [ \t\f\v] in 17 and 18 and horiz_space [ \t\f] in 16
// and older, each beside a comment ("--"{non_newline}*); the line break is
// newline [\n\r]; after it, special_whitespace ({space}+|{comment}{newline})
// with space [ \t\n\r\f\v] in 17 and 18 and [ \t\n\r\f] in 16 and older.
// This takes the bytes the versions agree on and stops at a vertical tab,
// which the reading refuses wherever it stands outside quoted content and
// comments (vtabRefused), so that its answer is that of every admitted
// version for every file that is not refused. It answers the length up to
// and including the quote, 0 when there is none, and whether that is sure:
// whole says that b holds all there is to read, so that a match cut at its
// end is none.
func continuation(b []byte, whole bool) (int, bool) {
	i := 0
	comment := func() bool {
		if i+1 < len(b) && b[i] == '-' && b[i+1] == '-' {
			i += 2
			for i < len(b) && b[i] != '\n' && b[i] != '\r' {
				i++
			}
			return true
		}
		return false
	}
	for i < len(b) {
		if b[i] == ' ' || b[i] == '\t' || b[i] == '\f' {
			i++
		} else if !comment() {
			break
		}
	}
	if i >= len(b) {
		return 0, whole
	}
	if b[i] != '\n' && b[i] != '\r' {
		return 0, true
	}
	i++
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\n', '\r', '\f':
			i++
			continue
		}
		if !comment() {
			break
		}
		// A comment counts here only with its line break.
		if i >= len(b) {
			return 0, whole
		}
		i++
	}
	if i >= len(b) {
		return 0, whole
	}
	if b[i] == '\'' {
		return i + 1, true
	}
	return 0, true
}

// decodeEscapes reads the backslash escapes of an E” string's content as the
// server does ("String Constants with C-Style Escapes"): \b \f \n \r \t, an
// octal byte of one to three digits, a hexadecimal byte of one or two digits
// after \x, a character of four or eight hexadecimal digits after \u or \U,
// and any other byte after a backslash taken as it is. A quote written twice
// was made one quote by the reading (quoted).
func decodeEscapes(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c != '\\' || i+1 >= len(raw) {
			b.WriteByte(c)
			continue
		}
		i++
		d := raw[i]
		digits := func(base, most int) (int, bool) {
			v, n := 0, 0
			for n < most && i+1 < len(raw) {
				x := digitValue(raw[i+1], base)
				if x < 0 {
					break
				}
				v = v*base + x
				i++
				n++
			}
			return v, n > 0
		}
		switch d {
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case '0', '1', '2', '3', '4', '5', '6', '7':
			i--
			v, _ := digits(8, 3)
			b.WriteByte(byte(v))
		case 'x':
			if v, ok := digits(16, 2); ok {
				b.WriteByte(byte(v))
			} else {
				b.WriteByte('x')
			}
		case 'u', 'U':
			want := 4
			if d == 'U' {
				want = 8
			}
			start := i
			if v, _ := digits(16, want); i-start == want {
				b.WriteRune(rune(v))
			} else {
				// The server refuses a short escape; the text is kept as
				// written, which names nothing the checks compare.
				b.WriteString(raw[start-1 : i+1])
			}
		default:
			b.WriteByte(d)
		}
	}
	return b.String()
}

func digitValue(c byte, base int) int {
	v := -1
	switch {
	case c >= '0' && c <= '9':
		v = int(c - '0')
	case c >= 'a' && c <= 'f':
		v = int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		v = int(c-'A') + 10
	}
	if v >= base {
		return -1
	}
	return v
}

// word reads a name or key word. One that is a string's prefix (E, B, X, N
// right before a quote) starts that string instead: only E” reads
// backslashes as escapes ("String Constants with C-Style Escapes").
func (in *inspector) word(c byte) {
	var b strings.Builder
	b.WriteByte(c)
	for {
		p := in.peek(1)
		if len(p) == 0 || !isIdentPart(p[0]) {
			break
		}
		d, _ := in.next()
		in.keep(d)
		if b.Len() < maxTokenText+1 {
			b.WriteByte(d)
		}
	}
	w := b.String()
	if p := in.peek(2); len(p) == 2 && p[0] == '&' && (p[1] == '\'' || p[1] == '"') && (w == "u" || w == "U") {
		// A string or a name with Unicode escapes (U&'...', U&"...",
		// "Lexical Structure"), whose value the server decodes, with an
		// escape character a UESCAPE clause may choose: a name the checks
		// compare could be spelled so that they do not see it. pg_dump never
		// writes the form, so it is refused. Its quotes end where those of
		// a plain string or name end, so the reading goes on as for one.
		in.statementRefusal(engine.RefuseUnknown, "postgresql.transfer.refuse.unicode")
	}
	if p := in.peek(1); len(p) == 1 && p[0] == '\'' && len(w) == 1 && strings.ContainsRune("eEbBxXnN", rune(w[0])) {
		in.next()
		in.keep('\'')
		in.add(fileToken{kind: tString, text: in.quoted('\'', w == "e" || w == "E")})
		return
	}
	up := strings.ToUpper(w)
	if in.trackBegin(w) && in.cur != nil && !in.cur.more {
		in.cur.beginAt = append(in.cur.beginAt, len(in.cur.tokens))
	}
	in.add(fileToken{kind: tWord, text: up})
}

// trackBegin follows psql's rule for a BEGIN ... END block in CREATE
// [OR REPLACE] FUNCTION or PROCEDURE, inside which a semicolon does not end
// the statement (psqlscan.l, the rule for {identifier}). It reports whether w
// is a BEGIN that opened a block.
func (in *inspector) trackBegin(w string) (opened bool) {
	if in.identifierCount == 0 {
		in.identifiers = [4]byte{}
	}
	switch strings.ToLower(w) {
	case "create", "function", "procedure", "or", "replace":
		if in.identifierCount < len(in.identifiers) {
			in.identifiers[in.identifierCount] = byte(strings.ToLower(w)[0])
		}
	}
	in.identifierCount++
	id := in.identifiers
	if id[0] == 'c' && (id[1] == 'f' || id[1] == 'p' || id[1] == 'o' && id[2] == 'r' && (id[3] == 'f' || id[3] == 'p')) && in.parenDepth == 0 {
		switch strings.ToLower(w) {
		case "begin":
			in.beginDepth++
			opened = true
		case "case":
			if in.beginDepth >= 1 {
				in.beginDepth++
			}
		case "end":
			if in.beginDepth > 0 {
				in.beginDepth--
			}
		}
	}
	return opened
}

// numberWindow bounds how far a number token is looked at; a longer one is
// refused.
const numberWindow = 64 << 10

// number reads a number as psql's lexer does: the longest match of its rules
// for numbers (psqlscan.l of PostgreSQL 17: decinteger {decdigit}(_?{decdigit})*,
// numeric, real, realfail, numericfail, and since 15 the "junk" rules
// integer_junk {decinteger}{identifier}, numeric_junk {numeric}{identifier}
// and real_junk {real}{identifier}, which take a name that follows a number at
// once as part of the one token). A name's later characters include the
// dollar sign (ident_cont), so that "1a$x$" is one token and no dollar quote
// starts in it. c is the first character, read.
func (in *inspector) number(c byte) {
	in.numberFrom(c, true)
}

// numberFrom reads the token that starts with c, a number (fraction true) or
// a parameter's dollar sign (fraction false: param \${decinteger} and
// param_junk \${decinteger}{identifier}).
func (in *inspector) numberFrom(c byte, fraction bool) string {
	b := append([]byte{c}, in.peek(numberWindow-1)...)
	end, sure := lexNumberEnd(b, fraction, len(b) < numberWindow)
	if !sure {
		in.statementRefusal(engine.RefuseUnknown, "postgresql.transfer.refuse.unknown")
	}
	var t strings.Builder
	t.WriteByte(c)
	for range end - 1 {
		d, _ := in.next()
		in.keep(d)
		if t.Len() < maxTokenText+1 {
			t.WriteByte(d)
		}
	}
	if fraction {
		in.add(fileToken{kind: tNumber, text: t.String()})
	}
	return t.String()
}

// lexNumberEnd is the length of the token at the start of b that psql's rules
// for numbers take (number), or, with fraction false, those for a parameter
// (b starts with its dollar sign). whole says that b holds all there is to
// read; the answer is not sure when a match runs to the end of a b that does
// not.
func lexNumberEnd(b []byte, fraction, whole bool) (int, bool) {
	sure := true
	at := func(i int) byte {
		if i < len(b) {
			return b[i]
		}
		if !whole {
			sure = false
		}
		return 0
	}
	// decinteger from i, which holds a digit: its end.
	decimal := func(i int) int {
		i++
		for {
			switch {
			case isDigit(at(i)):
				i++
			case at(i) == '_' && isDigit(at(i+1)):
				i += 2
			default:
				return i
			}
		}
	}
	// identifier from i, when one starts there: its end; i otherwise.
	name := func(i int) int {
		if !isIdentStart(at(i)) {
			return i
		}
		i++
		for isIdentPart(at(i)) {
			i++
		}
		return i
	}
	start := 0
	if !fraction {
		start = 1
	}
	best := 0
	take := func(e int) {
		if e > best {
			best = e
		}
	}
	base := -1 // the end of a decinteger or a numeric, for the exponent
	if isDigit(at(start)) {
		d := decimal(start)
		take(d)
		// integer_junk: a name may begin at any end of a decinteger,
		// which is before an underscore inside it or at its end.
		first := d
		for i := start; i < d; i++ {
			if b[i] == '_' {
				first = i
				break
			}
		}
		take(name(first))
		if first == d {
			take(name(d))
		}
		base = d
		if fraction && at(d) == '.' && at(d+1) != '.' {
			n := d + 1
			if isDigit(at(n)) {
				n = decimal(n)
			}
			take(n)
			take(name(n)) // numeric_junk
			base = n
		}
	} else if fraction && at(start) == '.' && isDigit(at(start+1)) {
		n := decimal(start + 1)
		take(n)
		take(name(n))
		base = n
	}
	if fraction && base >= 0 && (at(base) == 'e' || at(base) == 'E') {
		switch {
		case (at(base+1) == '+' || at(base+1) == '-') && isDigit(at(base+2)):
			r := decimal(base + 2)
			take(r)
			take(name(r)) // real_junk
		case at(base+1) == '+' || at(base+1) == '-':
			take(base + 2) // realfail
		case isDigit(at(base + 1)):
			r := decimal(base + 1)
			take(r)
			take(name(r))
		}
	}
	if best == 0 {
		best = 1
	}
	return best, sure
}

// dollar reads a dollar-quoted string ("Dollar-Quoted String Constants"), a
// parameter ($1, and a name that follows it at once, numberFrom), or a lone
// dollar sign. A dollar sign right after a name is
// part of the name (word).
func (in *inspector) dollar() {
	p := in.peek(1)
	if len(p) == 1 && p[0] >= '0' && p[0] <= '9' {
		in.add(fileToken{kind: tParam, text: in.numberFrom('$', false)})
		return
	}
	// The tag: empty, or a name without a dollar sign.
	n := 0
	for n < maxTag {
		q := in.peek(n + 1)
		if len(q) < n+1 {
			break
		}
		d := q[n]
		if d == '$' {
			break
		}
		if !(isIdentStart(d) || n > 0 && d >= '0' && d <= '9') {
			n = -1
			break
		}
		n++
	}
	q := in.peek(n + 1)
	if n < 0 || n >= maxTag || len(q) < n+1 || q[n] != '$' {
		if n >= maxTag {
			in.statementRefusal(engine.RefuseUnknown, "postgresql.transfer.refuse.unended")
		}
		in.add(fileToken{kind: tPunct, text: "$"})
		return
	}
	tag := "$" + string(q[:n]) + "$"
	for range n + 1 {
		d, _ := in.next()
		in.keep(d)
	}
	// The body, up to the same tag.
	match := 0 // bytes of the tag matched
	for {
		c, ok := in.next()
		if !ok {
			in.statementRefusal(engine.RefuseUnknown, "postgresql.transfer.refuse.unended")
			return
		}
		in.keep(c)
		switch {
		case c == tag[match]:
			match++
		case c == tag[0]:
			match = 1
		default:
			match = 0
		}
		if match == len(tag) {
			in.add(fileToken{kind: tDollar})
			return
		}
	}
}

// colon reads a colon: a cast (::), an assignment (:=), a slice's bound, or a
// psql variable, which psql replaces with its value before the server sees
// the text ("SQL Interpolation": :name, :'name', :"name", and :{?name}). A
// variable is refused: the text that would run is not the text inspected.
func (in *inspector) colon() {
	p := in.peek(1)
	switch {
	case len(p) == 1 && p[0] == ':':
		in.next()
		in.keep(':')
		in.add(fileToken{kind: tPunct, text: "::"})
	case len(p) == 1 && (isIdentStart(p[0]) || p[0] == '\'' || p[0] == '"' || p[0] == '{'):
		in.statementRefusal(engine.RefuseClientCommand, "postgresql.transfer.refuse.variable")
		in.add(fileToken{kind: tPunct, text: ":"})
	default:
		in.add(fileToken{kind: tPunct, text: ":"})
	}
}

// metaLine reads a line that starts with a backslash before any statement:
// the file's own \restrict or \unrestrict line, which pg_dump writes since
// 17.6 and which is fed blank (the import's own \restrict stands in its
// place), or another meta-command, which is refused.
func (in *inspector) metaLine() {
	line := in.line
	var b strings.Builder
	b.WriteByte('\\')
	for {
		p := in.peek(1)
		if len(p) == 0 || p[0] == '\n' {
			break
		}
		c, _ := in.next()
		if b.Len() < maxExcerpt {
			b.WriteByte(c)
		}
	}
	text := strings.TrimRight(b.String(), " \t\r")
	if restrictLine(text) {
		if len(in.out.Blank) >= engine.MaxBlankLines {
			in.refuse(engine.Refusal{Line: line, Rule: engine.RefuseClientCommand, Reason: "postgresql.transfer.refuse.meta", Excerpt: text})
			return
		}
		in.out.Blank = append(in.out.Blank, line)
		return
	}
	in.refuse(engine.Refusal{Line: line, Rule: engine.RefuseClientCommand, Reason: "postgresql.transfer.refuse.meta", Excerpt: text})
}

// restrictLine reports whether a line is pg_dump's \restrict or \unrestrict
// with its key (letters and digits; pg_dump's are 64 random ones).
func restrictLine(s string) bool {
	rest, ok := strings.CutPrefix(s, `\restrict `)
	if !ok {
		rest, ok = strings.CutPrefix(s, `\unrestrict `)
	}
	if !ok || rest == "" || len(rest) > 256 {
		return false
	}
	for _, c := range []byte(rest) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// metaInStatement refuses a backslash outside quotes inside a statement: psql
// takes it, and the rest of the line, as a meta-command.
func (in *inspector) metaInStatement() {
	in.statementRefusal(engine.RefuseClientCommand, "postgresql.transfer.refuse.meta")
	in.skipLine()
}

func (in *inspector) statementRefusal(rule string, reason engine.Text) {
	st := in.start()
	if st.refusal == nil {
		st.refusal = &engine.Refusal{Line: st.line, Rule: rule, Reason: reason}
	}
}

// end ends the current statement: semi says it ended with a semicolon.
func (in *inspector) end(semi bool) {
	st := in.cur
	in.cur = nil
	in.identifierCount = 0
	in.parenDepth, in.beginDepth = 0, 0
	afterCopy := in.afterCopy
	in.afterCopy = false
	if st == nil || len(st.tokens) == 0 && st.refusal == nil {
		if semi && afterCopy {
			// An empty statement (a semicolon alone) right after the rows
			// of a COPY: psql 17.12 of the lab sends it and then reads
			// nothing more of its input, the end the import writes after
			// the file included, and ends with status 0 (seen there).
			in.refuse(engine.Refusal{Line: in.line, Rule: engine.RefuseUnknown, Reason: "postgresql.transfer.refuse.empty_after_copy"})
		}
		return
	}
	if in.seen != nil {
		in.seen(st)
	}
	in.out.Statements++
	v, destructive := classifyFile(st)
	if !semi && st.refusal == nil {
		// The file ends inside a statement, or inside parentheses or a
		// block psql counts: the end the import writes after the file
		// (Command.InputEnd) would be read inside it (SELECT 1 AS and
		// the end's COMMIT are one statement), and inside parentheses or
		// a block the text psql sends is not one the server reads as it
		// was meant. pg_dump ends every statement.
		st.refusal = &engine.Refusal{Line: st.line, Rule: engine.RefuseUnknown, Reason: "postgresql.transfer.refuse.unended"}
	}
	if st.refusal != nil {
		v.rule, v.reason = st.refusal.Rule, st.refusal.Reason
		v.code, v.unknown = false, false
	}
	if v.rule == "" {
		in.pathFirst(st, &v)
	}
	if v.label != "" {
		in.kinds[v.label]++
	}
	in.out.Destructive += destructive
	switch {
	case v.code:
		in.out.Code++
	case v.unknown:
		in.out.Unknown++
	}
	if (v.code || v.unknown) && in.out.UnsureFrom == 0 {
		in.out.UnsureFrom = st.line
	}
	if v.rule != "" {
		in.refuse(engine.Refusal{Line: st.line, Rule: v.rule, Reason: v.reason, Excerpt: excerpt(st.excerpt)})
		return
	}
	if v.label == "COPY" {
		if !semi {
			// COPY at the file's end without its semicolon: its rows
			// would be the end the import writes.
			in.refuse(engine.Refusal{Line: st.line, Rule: engine.RefuseUnknown, Reason: "postgresql.transfer.refuse.copy_end", Excerpt: excerpt(st.excerpt)})
			return
		}
		in.copyData(st)
	}
}

// pathFirst holds the verdict "plain" to the search path the file runs
// under. pg_dump empties the path before every statement of its file that
// could resolve a name (SELECT pg_catalog.set_config('search_path', ”,
// false), after its SET lines only), so that each bare name it writes (a
// function such as lower, an operator, a type) is the server's own in
// pg_catalog ("search_path": pg_catalog is searched first where the path does
// not name it). The session's own path is the role's or the server's
// default, which may hold a schema where another role put a function or an
// operator of the same name that matches better and would run with the
// user's rights. So a statement is plain only after the file emptied the
// path itself, by pg_dump's line or SET search_path = ”; before it only the
// SET lines setStatement holds plain may stand. A SET of the path to anything
// else is not plain (setStatement), and what follows it is not plain either.
func (in *inspector) pathFirst(st *fileStatement, v *verdict) {
	t := st.tokens
	switch {
	case setsSearchPath(t):
		in.pathEmpty = !v.code && !v.unknown
	case len(st.pieces) == 0 && pgDumpSetConfig(t):
		in.pathEmpty = true
	case !in.pathEmpty && !v.code && !v.unknown && v.label != "SET":
		v.unknown = true
	}
}

// setsSearchPath says that t is a SET of the search path.
func setsSearchPath(t []fileToken) bool {
	if fileWord(t, 0) != "SET" {
		return false
	}
	i := 1
	if w := fileWord(t, i); w == "SESSION" || w == "LOCAL" {
		i++
	}
	return fileWord(t, i) == "SEARCH_PATH" || i < len(t) && t[i].kind == tQuoted && t[i].text == "search_path"
}

func excerpt(b []byte) string {
	s := strings.ToValidUTF8(string(b), "�")
	if len(s) > engine.RefusalExcerpt {
		s = s[:engine.RefusalExcerpt]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return strings.TrimSpace(s)
}

// copyData reads the rows that follow COPY ... FROM stdin, up to the line
// "\." or the end of the file ("COPY", "File Formats"; psql's handleCopyIn
// reads them from the file itself). psql goes on with what follows the
// statement's semicolon on its line only once the rows are in, so anything
// there but blanks is refused.
func (in *inspector) copyData(st *fileStatement) {
	// The rows must end with psql's own "\." before the file does: psql also
	// ends them at the end of its input (copy.c, handleCopyIn), which is the
	// end the import writes after the file (Command.InputEnd), so that the
	// end would be sent as rows and the transaction left to the server's
	// end of the session.
	atEnd := func() {
		in.refuse(engine.Refusal{Line: in.line, Rule: engine.RefuseUnknown, Reason: "postgresql.transfer.refuse.copy_end", Excerpt: excerpt(st.excerpt)})
	}
	rest := 0
	for {
		p := in.peek(1)
		if len(p) == 0 {
			atEnd()
			return
		}
		c, _ := in.next()
		if c == '\n' {
			break
		}
		if !fileSpace(c) || c == '\v' {
			rest++
		}
	}
	if rest > 0 {
		in.refuse(engine.Refusal{Line: st.line, Rule: engine.RefuseUnknown, Reason: "postgresql.transfer.refuse.after_copy", Excerpt: excerpt(st.excerpt)})
	}
	// The rows, line by line as psql reads them (fgets: a line ends at a
	// line feed only). psql ends them at a line that is exactly "\." and a
	// line feed, or "\.", a carriage return and a line feed, or at the end
	// of the file (copy.c, handleCopyIn, PostgreSQL 17); everything after
	// is read as statements. pg_dump ends them with "\." and a line feed.
	// The server ends them at "\." wherever a
	// backslash that is not itself escaped stands before the point, and
	// takes a carriage return as a line's end (copyfromparse.c,
	// CopyReadLineText). So that the two cannot end the rows at different
	// lines, and the rows are counted as the server counts them, a line
	// that holds a carriage return, a "\." that is not psql's own end, or a
	// backslash at its end is refused: pg_dump writes none of them (it
	// writes a carriage return in a value as \r).
	refused := false
	refuse := func(line int64) {
		if !refused {
			refused = true
			in.refuse(engine.Refusal{Line: line, Rule: engine.RefuseUnknown, Reason: "postgresql.transfer.refuse.copy_end"})
		}
	}
	for {
		if len(in.peek(1)) == 0 {
			if !refused {
				atEnd()
			}
			return
		}
		line := in.line
		// head holds the line's first bytes, n counts them; odd says that
		// the backslashes just read are an odd run, so that the next byte
		// is escaped; bad says that the line holds a carriage return or a
		// "\." the server would end the rows at.
		var head [4]byte
		n, odd, bad, ended := 0, false, false, false
		for {
			c, ok := in.next()
			if !ok {
				break
			}
			if c == '\n' {
				ended = true
				break
			}
			if n < len(head) {
				head[n] = c
			}
			n++
			switch {
			case c == '\r':
				bad = true
				odd = false
			case c == '\\':
				odd = !odd
			case odd && c == '.':
				bad = true
				odd = false
			default:
				odd = false
			}
		}
		switch {
		case n == 2 && head[0] == '\\' && head[1] == '.':
			// "\." alone with a line feed: psql's end and the server's. At
			// the end of the file without a line feed, psql does not take
			// it for its end and sends it on, and the server refuses it
			// ("end-of-copy marker corrupt", seen with the lab's psql 17):
			// refused, as a line the two read otherwise.
			if !ended {
				refuse(line)
			}
			in.afterCopy = true
			return
		case ended && n == 3 && string(head[:3]) == "\\.\r":
			// psql's end as well; the server's too, unless it reads the
			// carriage return otherwise than the rows' own line ends.
			refuse(line)
			return
		case bad || odd && ended:
			refuse(line)
		}
		in.out.Rows++
	}
}

func (in *inspector) finishKinds() {
	for w, n := range in.kinds {
		in.out.Kinds = append(in.out.Kinds, engine.StatementKind{Words: w, Count: n})
	}
	sort.Slice(in.out.Kinds, func(a, b int) bool {
		x, y := in.out.Kinds[a], in.out.Kinds[b]
		if x.Count != y.Count {
			return x.Count > y.Count
		}
		return x.Words < y.Words
	})
	if len(in.out.Kinds) > engine.MaxInspectionKinds {
		in.out.Kinds, in.out.KindsCut = in.out.Kinds[:engine.MaxInspectionKinds], true
	}
}

// dangerous are functions that reach beyond the database: the server's files
// and directories, programs and other servers, the server's own state and
// other sessions, and settings by name (set_config, which takes role and
// session_authorization as well; pg_dump's one use of it is allowed by its
// exact form). "System Administration Functions", "Large Objects" (the
// server-side lo_import and lo_export), "dblink". A function of these names is
// refused wherever it stands outside a string. Inside a function's body given
// as a string, which this reading does not look into, the user's own rights
// decide; the import refuses a user who holds the rights rights.go counts,
// EXECUTE on such a function among them, and the file is counted as code.
//
// The functions that run a text as SQL, or whose effect the console cannot
// tell, are those of the console's own list (sql.go, acting and
// actingPrefixes, as unknown): one list for both, so that the two cannot
// drift. A call of one, a name followed by "(", is refused wherever it stands
// outside a string (runsText): the text it runs could change a setting that
// changes how the rest of the file is read (query_to_xml running set_config).
var dangerous = map[string]bool{
	"pg_read_file": true, "pg_read_binary_file": true, "pg_stat_file": true, "pg_ls_dir": true,
	"pg_ls_logdir": true, "pg_ls_waldir": true, "pg_ls_tmpdir": true, "pg_ls_archive_statusdir": true,
	"pg_ls_logicalsnapdir": true, "pg_ls_logicalmapdir": true, "pg_ls_replslotdir": true, "pg_ls_summariesdir": true,
	"lo_import": true, "lo_export": true,
	"pg_file_write": true, "pg_file_rename": true, "pg_file_unlink": true, "pg_file_sync": true, "pg_logdir_ls": true,
	"dblink": true, "dblink_exec": true, "dblink_connect": true, "dblink_connect_u": true, "dblink_send_query": true,
	"dblink_open": true, "dblink_fetch": true,
	"pg_reload_conf": true, "pg_rotate_logfile": true, "pg_terminate_backend": true, "pg_cancel_backend": true,
	"pg_promote": true, "pg_switch_wal": true, "pg_create_restore_point": true, "pg_backup_start": true,
	"pg_backup_stop": true, "pg_create_physical_replication_slot": true, "pg_create_logical_replication_slot": true,
	"pg_drop_replication_slot": true, "pg_replication_origin_create": true, "pg_log_backend_memory_contexts": true,
	"set_config": true,
}

// runsText reports whether a function name, as written (a word, which the
// server folds to lower case, or a quoted name), is one the console's list
// classes as of unknown effect (dangerous).
func runsText(name string, word bool) bool {
	if word {
		name = strings.ToLower(name)
	}
	for _, p := range actingPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	e, ok := acting[name]
	return ok && e == engine.EffectUnknown
}
