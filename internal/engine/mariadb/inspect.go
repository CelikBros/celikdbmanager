package mariadb

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file reads an import file before anything of it runs, and refuses what
// an import must not do (engine.Transfers.Inspect). It reads in two steps, as
// the file will be read when it runs.
//
// First, as the mariadb client cuts it into the texts it sends (client/mysql.cc
// of MariaDB 11.8: read_and_execute and add_line), under the import's options
// (--batch --binary-mode, Import): line by line; strings in single and double
// quotes, in which a backslash escapes the next byte, and names in backticks;
// the delimiter, which ends a text wherever it stands outside strings, names
// and plain comments, also inside an executed comment and inside a word; the
// client's DELIMITER command; "#" and "-- " comments and plain /* */ comments,
// which the client takes out. Where the client and the server could read the
// same bytes otherwise, the file is refused:
//   - A backslash outside strings is a command of the client's own (\C, \d and,
//     without --binary-mode, others): refused.
//   - DELIMITER is the client's command. It is taken alone on its line, where
//     no text has begun, with one of the delimiters mariadb-dump and people
//     write (";", ";;", "//", "$$"); anywhere else the client runs it in the
//     middle of a line (add_line matches "delimiter " wherever it stands
//     outside strings and plain comments, inside words too): refused.
//   - A line that starts with "--" or "#" the client may drop whole before it
//     looks at the line (read_and_execute), also inside a plain comment and
//     whatever the byte after "--": where no text has begun the line is
//     dropped, as by both rules; inside a statement such a line is taken only
//     where the server reads it as a comment as well ("#", "-- "); inside a
//     comment it is refused.
//   - A comment inside an executed comment, "/*+", "*/" inside a string inside
//     an executed comment: refused.
//   - Control bytes outside strings other than tab, line feed, vertical tab,
//     form feed and carriage return, a NUL byte anywhere, text that is not
//     UTF-8: refused.
//   - The first line mariadb-dump writes, /*M!999999\- enable the sandbox mode */,
//     turns the client's sandbox on. The import turns it on itself
//     (--sandbox), and the line, whose backslash command the client refuses
//     under --binary-mode, is fed blank (Inspection.Blank).
//
// Second, each text as the server reads it, with the lexer of sql.go (its
// rules are the server's, sql/sql_lex.cc), under the import's own reading:
// backslashes escape inside strings and double quotes quote strings, which the
// import checks of the server's modes (Import). A text may hold several
// statements, which the server runs one after another: they are cut at
// semicolons outside parentheses and compound blocks, as the console cuts
// them (blocks). An executed comment is taken only where the server runs its
// content: /*! and /*M! without a version, /*!NNNNN with NNNNN below 50700,
// six-digit versions up to the server's own (sql_lex.cc, the version rule of
// the executed comment). A token the server may cut otherwise (touch,
// unread) is refused.
//
// What runs is decided by an allow-list: the statements mariadb-dump writes,
// each checked for what it may do; everything else refuses as unknown.
// Some words are refused wherever they stand, a definition's body included,
// since the body runs when the file calls it or a trigger fires while the rows
// load: rights (GRANT, REVOKE), files (LOAD, LOAD_FILE, OUTFILE, DUMPFILE,
// DIRECTORY), the server beyond the database (GLOBAL, INSTALL, UNINSTALL,
// SONAME, KILL, SHUTDOWN, TABLESPACE, CREATE, ALTER and DROP of a DATABASE or
// SERVER, any name qualified by one of the server's own databases), users
// (CREATE, ALTER, DROP and RENAME of a USER or ROLE, IDENTIFIED, SET
// PASSWORD), switches (USE, SET ROLE, SET DEFAULT ROLE) and statements built at
// run time (PREPARE, EXECUTE, IMMEDIATE, DEALLOCATE). The import's refusal of a
// privileged user (Import) stands behind it.

// The bounds of what the inspection keeps.
const (
	// maxPiece is the longest text the client sends that is read; a longer
	// one is refused. mariadb-dump writes rows in statements of about 1 MiB
	// (--net-buffer-length).
	maxPiece = 16 << 20
	// maxFileTokens is the most tokens of one statement kept for its class.
	// A longer INSERT or REPLACE is classed by its first maxFileTokens; any
	// other longer statement is refused.
	maxFileTokens = 1 << 14
	// maxBodyTokens is the most tokens of a definition (a routine, a trigger,
	// an event) kept, all of whose words are looked at.
	maxBodyTokens = 1 << 18
	// maxLineExcerpt is the most of a line kept for a refusal.
	maxLineExcerpt = 2 * engine.RefusalExcerpt
	// maxLine is the longest line read; a longer one refuses the file. The
	// client reads a line into a buffer that grows to 1 GiB
	// (client/mysql.cc: batch_readline_init(MAX_BATCH_BUFFER_SIZE), 1024L *
	// 1024L * 1024L) and, past it, cuts the line there and reads the rest
	// as a line of its own (client/readline.cc, intern_read_line: "break
	// line here", truncated), where this reading would go on with the
	// same line: a table was once made so behind a comment.
	// No text longer than maxPiece is run, so no longer line is needed.
	maxLine = maxPiece
)

// sandboxLine is the first line mariadb-dump writes since 11.4.2 (and the
// releases of May 2024 of the older series).
const sandboxLine = `/*M!999999\- enable the sandbox mode */`

// delimiters are the delimiters the client's DELIMITER may set.
var delimiters = map[string]bool{";": true, ";;": true, "//": true, "$$": true}

// inspectSettings is what the reading depends on.
type inspectSettings struct {
	// version is the server's version as executed comments compare it
	// (versionID).
	version int
	// account is CURRENT_USER() of the session: user@host.
	account string
	// database is the import's database.
	database string
	// visible are the databases the server lists to the session's user
	// (information_schema.SCHEMATA): those it holds some right on.
	visible []string
}

// otherDatabase reports whether a qualifier names a database other than the
// import's that the user could reach: one of the server's own, or one the
// server lists to the user. Names are compared without case, so that the
// check errs towards refusing where the server's lower_case_table_names
// would compare them so.
func (s inspectSettings) otherDatabase(name string) bool {
	if name == s.database {
		return false
	}
	if systemDatabase(name) {
		return true
	}
	for _, v := range s.visible {
		if strings.EqualFold(v, name) {
			return true
		}
	}
	return false
}

// fileStatement is one statement as the server reads it.
type fileStatement struct {
	line   int64
	start  int // offset of its first token in its text
	tokens []token
	// capped: tokens are no longer kept; depthAtCap is the open compound
	// blocks when they stopped.
	capped     bool
	depthAtCap int
	// rows of an INSERT or REPLACE: values is set after VALUES.
	rows   int64
	values bool
	// ins follows an INSERT's or a REPLACE's shape (insertShape).
	ins *insertShape
	// refusal is the first refusal found while reading.
	refusal *engine.Refusal
}

func (st *fileStatement) refuse(rule string, reason engine.Text) {
	if st.refusal == nil {
		st.refusal = &engine.Refusal{Line: st.line, Rule: rule, Reason: reason}
	}
}

// inspector reads one file.
type inspector struct {
	set   inspectSettings
	r     *bufio.Reader
	ctx   context.Context
	count int64
	err   error
	line  int64
	out   engine.Inspection
	kinds map[string]int64
	// The client's state.
	delim string
	quote byte // the quote of the string or name open, or 0
	plain bool // a plain comment is open
	exec  bool // an executed comment is open
	// The text being read: piece holds it from its first byte that is not
	// white space or a comment the client takes out.
	piece     []byte
	content   bool
	pieceLine int64
	over      bool
	refusal   *engine.Refusal
	// The text's check.
	pending []byte
	badText bool
	// lineLen counts the bytes of the current line; longLine says that a
	// line passed maxLine.
	lineLen  int64
	longLine bool
	// saved are the user variables that hold the value a setting had, by the
	// variable's name in lower case: the setting's name in lower case. A
	// variable is forgotten when any statement names it, and every one when
	// a statement may run code of the session's (runsCode), which could set
	// it.
	saved map[string]string
	// doubt says that a setting that changes how the file is read was
	// restored from a variable the inspection cannot be sure of: from then
	// on, every byte of the file must read alike under any value
	// (neutral); doubtRefused says that the refusal was made.
	doubt, doubtRefused bool
	// sent, when set, is given each text as the client sends it: the
	// differential test of the readings compares them with what the client
	// sent.
	sent func(text string)
}

func inspect(ctx context.Context, file io.Reader, set inspectSettings) (engine.Inspection, error) {
	return inspectSending(ctx, file, set, nil)
}

// inspectSending is inspect, giving sent each text as the client sends it.
func inspectSending(ctx context.Context, file io.Reader, set inspectSettings, sent func(text string)) (engine.Inspection, error) {
	in := &inspector{set: set, r: bufio.NewReaderSize(file, 256<<10), ctx: ctx, line: 1, kinds: make(map[string]int64),
		delim: ";", saved: make(map[string]string), sent: sent}
	if err := in.run(); err != nil {
		return engine.Inspection{}, err
	}
	in.finishKinds()
	return in.out, nil
}

// next reads one byte, keeping the line count and checking the text.
func (in *inspector) next() (byte, bool) {
	if in.err != nil {
		return 0, false
	}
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
	if in.doubt && !neutral(c) {
		in.doubtRefusal(in.line)
	}
	if c == '\n' {
		in.line++
		in.lineLen = 0
	} else if in.lineLen++; in.lineLen > maxLine && !in.longLine {
		in.longLine = true
		in.refuse(engine.Refusal{Line: in.line, Rule: engine.RefuseUnknown, Reason: "mariadb.transfer.refuse.line"})
	}
	return c, true
}

// neutral reports whether a byte is read alike under every mode and client
// character set the server may be in: an ASCII byte other than a backslash,
// which NO_BACKSLASH_ESCAPES changes in strings (and the client follows the
// server's mode there, client/mysql.cc, add_line), and a double quote, which
// ANSI_QUOTES makes quote a name. Every character set the server takes for a
// client is a superset of ASCII ("Supported Character Sets and Collations":
// ucs2, utf16 and utf32 are not allowed as the client's); a byte past ASCII
// may start a character of two bytes whose second is a backslash or a quote
// in some of them (gbk, big5, sjis).
func neutral(c byte) bool {
	return c < 0x80 && c != '\\' && c != '"'
}

// doubtRefusal refuses, once, the text that follows a setting restored from
// a variable whose value the inspection cannot be sure of (setting), where
// that text is not read alike under every value the setting could take.
func (in *inspector) doubtRefusal(line int64) {
	if in.doubtRefused {
		return
	}
	in.doubtRefused = true
	in.refuse(engine.Refusal{Line: line, Rule: engine.RefuseEncoding, Reason: "mariadb.transfer.refuse.restore"})
}

func (in *inspector) peek(n int) []byte {
	b, _ := in.r.Peek(n)
	return b
}

// peekIs reports whether the bytes after the current one are s.
func (in *inspector) peekIs(s string) bool {
	return string(in.peek(len(s))) == s
}

// checkText refuses, once, a file that is not UTF-8 or holds a NUL byte.
func (in *inspector) checkText(c byte) {
	if len(in.pending) == 0 && c < 0x80 {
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
	in.refuse(engine.Refusal{Line: in.line, Rule: engine.RefuseEncoding, Reason: "mariadb.transfer.refuse.text"})
}

func (in *inspector) refuse(r engine.Refusal) {
	if len(in.out.Refusals) >= engine.MaxRefusals {
		in.out.RefusalsCut = true
		return
	}
	in.out.Refusals = append(in.out.Refusals, r)
}

// put adds a byte of the text that the client sends.
func (in *inspector) put(c byte) {
	if !in.content {
		in.content = true
		in.pieceLine = in.line
	}
	in.keep(c)
}

// keep adds a byte that is part of the text only once it has begun (white
// space, a comment the client takes out).
func (in *inspector) keep(c byte) {
	if !in.content || in.over {
		return
	}
	if len(in.piece) >= maxPiece {
		in.over = true
		in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.long")
		return
	}
	in.piece = append(in.piece, c)
}

// pieceRefuse refuses the text being read.
func (in *inspector) pieceRefuse(rule string, reason engine.Text) {
	if !in.content {
		in.content = true
		in.pieceLine = in.line
	}
	if in.refusal == nil {
		in.refusal = &engine.Refusal{Line: in.pieceLine, Rule: rule, Reason: reason}
	}
}

// restOfLine reads the bytes up to the end of the line, which it leaves.
func (in *inspector) restOfLine(keep bool) []byte {
	var b []byte
	for {
		p := in.peek(1)
		if len(p) == 0 || p[0] == '\n' {
			return b
		}
		c, _ := in.next()
		if keep && len(b) < maxLineExcerpt {
			b = append(b, c)
		}
	}
}

// run reads the whole file.
func (in *inspector) run() error {
	in.firstLine()
	lineStart := true
	for in.err == nil {
		if lineStart && in.quote == 0 && in.startLine() {
			continue
		}
		c, ok := in.next()
		if !ok {
			break
		}
		lineStart = c == '\n'
		in.byteOf(c)
	}
	if in.err != nil {
		return in.err
	}
	if in.quote != 0 || in.plain {
		in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.unended")
	}
	// The client sends what is left at the end of the file.
	in.endPiece()
	return in.err
}

// firstLine feeds mariadb-dump's sandbox line blank.
func (in *inspector) firstLine() {
	p := in.peek(len(sandboxLine) + 64)
	end := bytes.IndexByte(p, '\n')
	if end < 0 {
		end = len(p)
	}
	if string(bytes.TrimRight(p[:end], " \t\r")) != sandboxLine {
		return
	}
	in.restOfLine(false)
	in.out.Blank = append(in.out.Blank, 1)
}

// startLine looks at a line's start, outside strings, as the client does
// before it reads the line's bytes. It reports whether it read the whole line.
func (in *inspector) startLine() bool {
	p := in.peek(3)
	comment := len(p) >= 1 && p[0] == '#' || len(p) >= 2 && p[0] == '-' && p[1] == '-'
	switch {
	case in.plain:
		if comment {
			in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.comment_line")
		}
		return false
	case comment && !in.content:
		in.restOfLine(false)
		return true
	case comment && in.exec:
		in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.executed")
		return false
	case comment:
		if p[0] == '-' && len(p) == 3 && !isSpace(p[2]) {
			in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.comment_line")
		}
		return false
	case !in.content && delimiterCommand(in.peekLine()):
		in.delimiterLine()
		return true
	}
	return false
}

// peekLine returns the start of the line ahead, without its end.
func (in *inspector) peekLine() []byte {
	p := in.peek(maxLineExcerpt)
	if end := bytes.IndexByte(p, '\n'); end >= 0 {
		p = p[:end]
	}
	return p
}

// delimiterCommand reports whether a line is the client's DELIMITER command:
// its first word, after spaces and tabs.
func delimiterCommand(line []byte) bool {
	s := strings.TrimLeft(string(line), " \t")
	if len(s) < len("delimiter") || !strings.EqualFold(s[:len("delimiter")], "delimiter") {
		return false
	}
	rest := s[len("delimiter"):]
	return rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\r'
}

// delimiterLine reads a DELIMITER line: the new delimiter is its argument, the
// first run of bytes without white space.
func (in *inspector) delimiterLine() {
	line := in.line
	text := in.restOfLine(true)
	fields := strings.Fields(string(text))
	if len(fields) >= 2 && len(fields[1]) <= maxDelimiter {
		in.delim = fields[1]
	}
	if len(fields) != 2 || !delimiters[fields[1]] {
		in.refuse(engine.Refusal{Line: line, Rule: engine.RefuseClientCommand, Reason: "mariadb.transfer.refuse.delimiter",
			Excerpt: excerptOf(string(text))})
	}
}

// atDelimiter reports whether the client's delimiter starts at the byte c just
// read.
func (in *inspector) atDelimiter(c byte) bool {
	return c == in.delim[0] && in.peekIs(in.delim[1:])
}

// byteOf reads one byte as the client does (add_line).
func (in *inspector) byteOf(c byte) {
	switch {
	case in.quote != 0:
		in.put(c)
		switch {
		case c == '\\' && in.quote != '`':
			p := in.peek(1)
			if len(p) == 1 && p[0] == '\n' {
				// What the client sends of a backslash at the end of a
				// line inside a string is not the server's reading.
				in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.reading")
			}
			if d, ok := in.next(); ok {
				in.put(d)
			}
		case c == in.quote:
			// A quote written twice closes and opens again.
			in.quote = 0
		case c == '*' && in.exec && in.peekIs("/"):
			in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.executed")
		}
		return
	case in.plain:
		in.keep(c)
		if c == '*' && in.peekIs("/") {
			d, _ := in.next()
			in.keep(d)
			in.plain = false
		}
		return
	case in.atDelimiter(c):
		for range len(in.delim) - 1 {
			in.next()
		}
		in.endPiece()
		return
	case isSpace(c):
		in.keep(c)
	case c == '\\':
		in.pieceRefuse(engine.RefuseClientCommand, "mariadb.transfer.refuse.command")
		in.put(c)
	case (c == 'd' || c == 'D') && in.delimiterWord():
		in.pieceRefuse(engine.RefuseClientCommand, "mariadb.transfer.refuse.delimiter")
		in.put(c)
	case c == '#' || c == '-' && in.peekIs("-") && (len(in.peek(2)) < 2 || isSpace(in.peek(2)[1])):
		if in.exec {
			in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.executed")
		}
		// The client takes the comment out; a space stands for it.
		in.keep(' ')
		in.restOfLine(false)
	case c == '-' && in.peekIs("-") && !in.content:
		// "--" and a byte that is not white space where no text has begun:
		// a comment to the client, which the server never sees, unless the
		// client reads it otherwise.
		in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.comment_line")
		in.put(c)
	case c == '/' && (in.peekIs("*!") || in.peekIs("*M!")):
		// An opener inside an open one is refused as the server reads it
		// (readPiece).
		in.exec = true
		in.put(c)
	case c == '/' && in.peekIs("*"):
		if in.exec || in.peekIs("*+") {
			in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.executed")
		}
		in.keep(c)
		d, _ := in.next()
		in.keep(d)
		in.plain = true
	case c == '*' && in.exec && in.peekIs("/"):
		in.put(c)
		d, _ := in.next()
		in.put(d)
		in.exec = false
	case c == '\'' || c == '"' || c == '`':
		in.quote = c
		in.put(c)
	case c < ' ' || c == 0x7f:
		in.pieceRefuse(engine.RefuseUnknown, "mariadb.transfer.refuse.control")
		in.put(c)
	default:
		in.put(c)
	}
}

// delimiterWord reports whether "delimiter" and a space or a tab start at the
// byte just read, d or D (add_line: the client runs DELIMITER there).
func (in *inspector) delimiterWord() bool {
	p := in.peek(len("elimiter "))
	return len(p) == len("elimiter ") && strings.EqualFold(string(p[:8]), "elimiter") && (p[8] == ' ' || p[8] == '\t')
}

// endPiece ends the text being read: the client sends it.
func (in *inspector) endPiece() {
	text, line, refusal := string(in.piece), in.pieceLine, in.refusal
	content := in.content
	in.piece, in.content, in.over, in.refusal, in.exec = in.piece[:0], false, false, nil, false
	if len(in.piece) == 0 && cap(in.piece) > 1<<20 {
		in.piece = nil
	}
	if !content {
		return
	}
	if in.sent != nil {
		in.sent(text)
	}
	if refusal != nil {
		in.out.Statements++
		refusal.Excerpt = excerptOf(text)
		in.refuse(*refusal)
		return
	}
	in.readPiece(text, line)
}

// readPiece reads a text the client sends as the server reads it, statement
// by statement.
func (in *inspector) readPiece(text string, line int64) {
	l := &lexer{s: text, m: mode{backslashes: true}}
	lines, at := line, 0
	lineOf := func(pos int) int64 {
		lines += int64(strings.Count(text[at:pos], "\n"))
		at = pos
		return lines
	}
	// A text that holds a semicolon with more after it must be one
	// statement the server reads whole (oneStatement); every other text
	// is at most one statement and the semicolon at its end.
	whole := false
	if several(text) {
		v, ok := withoutMarkers(text)
		if !ok || !oneStatement(v) {
			in.out.Statements++
			in.refuse(engine.Refusal{Line: line, Rule: engine.RefuseUnknown, Reason: "mariadb.transfer.refuse.pieces", Excerpt: excerptOf(text)})
			return
		}
		whole = true
	}
	var st *fileStatement
	var b blocks
	parens := 0
	var prev [3]token
	n := 0
	for {
		wasExec := l.exec
		t, ok := l.next()
		if !ok {
			break
		}
		n++
		if n&0x3fff == 0 && in.ctx.Err() != nil {
			in.err = in.ctx.Err()
			return
		}
		if st == nil {
			st = &fileStatement{line: lineOf(t.start), start: t.start}
			prev = [3]token{}
		}
		if t.kind == tokMarker {
			if t.opener {
				if wasExec || !in.runs(text[t.start:t.end]) {
					st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.executed")
				}
			}
			continue
		}
		switch {
		case t.open:
			// Not reached while the first stage reads quotes as this lexer
			// does (it refuses an open one first); kept in case the two
			// readings ever part.
			st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.unended")
		case t.touch || t.unread:
			st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.reading")
		}
		if isOther(t, ";") && parens == 0 && !whole {
			if l.exec {
				// A statement that ends inside an executed comment leaves
				// the rest of the comment to the next one.
				st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.executed")
			}
			doubt := in.doubt
			in.finish(st, text)
			if in.doubt && !doubt {
				// The rest of this text was read before the doubt began
				// (next checks what is read after it).
				for i := t.end; i < len(text); i++ {
					if !neutral(text[i]) {
						in.doubtRefusal(lineOf(t.end) + int64(strings.Count(text[t.end:i], "\n")))
						break
					}
				}
			}
			st, b = nil, blocks{}
			continue
		}
		switch {
		case isOther(t, "("):
			if parens == 0 && st.values {
				st.rows++
			}
			parens++
		case isOther(t, ")"):
			if parens > 0 {
				parens--
			}
		}
		switch {
		case st.ins != nil:
			st.ins.feed(t)
		case st.tokens == nil && !st.capped && (isWord(t, "INSERT") || isWord(t, "REPLACE")):
			st.ins = &insertShape{}
		}
		in.anywhere(st, t, prev, text)
		in.keepToken(st, t, &b, parens)
		prev = [3]token{t, prev[0], prev[1]}
	}
	if st != nil {
		if l.exec {
			st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.executed")
		}
		in.finish(st, text)
	}
}

// runs reports whether the server runs what an executed comment's opener
// starts, by the version it names (sql_lex.cc): with no digits after "!", the
// content runs; with five or six digits, it runs when the version is at most
// the server's and either the comment is MariaDB's (/*M!) or the version is
// below 50700 or has six digits. Fewer than five digits, or more than six,
// read otherwise here than there.
func (in *inspector) runs(opener string) bool {
	maria := strings.HasPrefix(opener, "/*M!")
	digits := strings.TrimPrefix(strings.TrimPrefix(opener, "/*M!"), "/*!")
	if digits == "" {
		return true
	}
	if len(digits) != 5 && len(digits) != 6 {
		return false
	}
	version := 0
	for _, c := range digits {
		version = version*10 + int(c-'0')
	}
	return version <= in.set.version && (maria || version < 50700 || version > 99999)
}

// keepToken keeps a statement's token for its class, within the bounds.
func (in *inspector) keepToken(st *fileStatement, t token, b *blocks, parens int) {
	if !st.capped {
		limit := maxFileTokens
		if len(st.tokens) >= limit && definition(view(st.tokens)) {
			limit = maxBodyTokens
		}
		if len(st.tokens) < limit {
			st.tokens = append(st.tokens, t)
			if parens == 0 && t.kind == tokWord {
				in.values(st, t)
			}
			return
		}
		st.capped = true
		st.depthAtCap = b.depth(st.tokens)
		if w := view(st.tokens).word(0); w != "INSERT" && w != "REPLACE" {
			st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.long")
		}
	}
	if t.kind == tokWord {
		switch t.word {
		case "BEGIN", "CASE", "LOOP", "WHILE", "REPEAT", "IF", "FOR", "END":
			// Where a statement is no longer kept, where it ends would not
			// be told.
			st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.long")
		}
		if parens == 0 {
			in.values(st, t)
		}
	}
}

// values follows the rows of an INSERT or REPLACE: each pair of parentheses
// after VALUES outside others is a row.
func (in *inspector) values(st *fileStatement, t token) {
	switch w := view(st.tokens).word(0); {
	case w != "INSERT" && w != "REPLACE":
	case t.word == "VALUES" || t.word == "VALUE":
		st.values = true
	case t.word == "ON" || t.word == "SELECT" || t.word == "RETURNING":
		st.values = false
	}
}

// definition reports whether a statement makes a routine, a trigger or an
// event, whose body is kept whole.
func definition(v view) bool {
	if v.word(0) != "CREATE" {
		return false
	}
	h := head(v)
	switch v.word(h.kind) {
	case "PROCEDURE", "FUNCTION", "TRIGGER", "EVENT":
		return true
	}
	return false
}

// The words refused wherever they stand, with their rule and reason.
var refusedWords = map[string]struct {
	rule   string
	reason engine.Text
}{
	"GRANT":      {engine.RefuseRights, "mariadb.transfer.refuse.rights"},
	"REVOKE":     {engine.RefuseRights, "mariadb.transfer.refuse.rights"},
	"LOAD":       {engine.RefuseShellOrFiles, "mariadb.transfer.refuse.files"},
	"LOAD_FILE":  {engine.RefuseShellOrFiles, "mariadb.transfer.refuse.files"},
	"OUTFILE":    {engine.RefuseShellOrFiles, "mariadb.transfer.refuse.files"},
	"DUMPFILE":   {engine.RefuseShellOrFiles, "mariadb.transfer.refuse.files"},
	"DIRECTORY":  {engine.RefuseShellOrFiles, "mariadb.transfer.refuse.files"},
	"GLOBAL":     {engine.RefuseOutside, "mariadb.transfer.refuse.outside"},
	"INSTALL":    {engine.RefuseOutside, "mariadb.transfer.refuse.outside"},
	"UNINSTALL":  {engine.RefuseOutside, "mariadb.transfer.refuse.outside"},
	"SONAME":     {engine.RefuseOutside, "mariadb.transfer.refuse.outside"},
	"KILL":       {engine.RefuseOutside, "mariadb.transfer.refuse.outside"},
	"SHUTDOWN":   {engine.RefuseOutside, "mariadb.transfer.refuse.outside"},
	"TABLESPACE": {engine.RefuseOutside, "mariadb.transfer.refuse.outside"},
	"IDENTIFIED": {engine.RefuseUsers, "mariadb.transfer.refuse.users"},
	"PREPARE":    {engine.RefuseUnknown, "mariadb.transfer.refuse.dynamic"},
	"EXECUTE":    {engine.RefuseUnknown, "mariadb.transfer.refuse.dynamic"},
	"IMMEDIATE":  {engine.RefuseUnknown, "mariadb.transfer.refuse.dynamic"},
	"DEALLOCATE": {engine.RefuseUnknown, "mariadb.transfer.refuse.dynamic"},
	// The import gives the session its time limit from outside (Import);
	// the file may not lift it, also not in a body that runs later.
	"MAX_STATEMENT_TIME": {engine.RefuseUnknown, "mariadb.transfer.refuse.timeout"},
	// The import finds its client's connection by a named lock (Import,
	// StopImport); the file may not give it back.
	"RELEASE_LOCK":      {engine.RefuseUnknown, "mariadb.transfer.refuse.lock"},
	"RELEASE_ALL_LOCKS": {engine.RefuseUnknown, "mariadb.transfer.refuse.lock"},
}

// anywhere refuses, in any statement and wherever it stands, what an import
// must never do. prev holds the tokens before t, the nearest first.
func (in *inspector) anywhere(st *fileStatement, t token, prev [3]token, text string) {
	verb := func(words ...string) bool {
		// The word before t, or before OR REPLACE before t.
		p := prev[0].word
		if prev[0].kind == tokWord && p == "REPLACE" && isWord(prev[1], "OR") {
			p = prev[2].word
			if prev[2].kind != tokWord {
				p = ""
			}
		} else if prev[0].kind != tokWord {
			p = ""
		}
		for _, w := range words {
			if p == w {
				return true
			}
		}
		return false
	}
	if isWord(prev[0], "USE") && !isWord(t, "INDEX") && !isWord(t, "KEY") {
		st.refuse(engine.RefuseSwitch, "mariadb.transfer.refuse.switch")
	}
	// Qualified names, wherever they stand (a body, every action of every
	// statement, a subquery): a name before a point that names a database
	// other than the import's the user could reach, the first part of a
	// name of three parts (database.table.column), and the qualifier of a
	// qualified name a parenthesis follows (database.function(...), or a
	// table's columns after its name) are each a database ("Identifier
	// Qualifiers"), which must be the import's. A name of two parts may be
	// a table and its column, so that it is judged by the first rule only;
	// Import refuses a user to whom the server lists any other database, so
	// that no other one can be reached by a name at all.
	name := func(x token) bool { return x.kind == tokWord || x.kind == tokQuoted }
	switch {
	case isOther(t, ".") && name(prev[0]) && in.set.otherDatabase(nameText(text, prev[0])):
		st.refuse(engine.RefuseOutside, "mariadb.transfer.refuse.outside")
	case isOther(t, ".") && name(prev[0]) && isOther(prev[1], ".") && name(prev[2]) && nameText(text, prev[2]) != in.set.database,
		isOther(t, "(") && name(prev[0]) && isOther(prev[1], ".") && name(prev[2]) && nameText(text, prev[2]) != in.set.database:
		st.refuse(engine.RefuseOutside, "mariadb.transfer.refuse.outside")
	}
	if t.kind == tokQuoted {
		// A setting's or a function's name may be quoted (SET
		// `max_statement_time` = 0).
		switch w := strings.ToUpper(unquoted(t)); w {
		case "MAX_STATEMENT_TIME", "RELEASE_LOCK", "RELEASE_ALL_LOCKS":
			st.refuse(refusedWords[w].rule, refusedWords[w].reason)
		}
	}
	if t.kind != tokWord {
		return
	}
	if r, ok := refusedWords[t.word]; ok {
		st.refuse(r.rule, r.reason)
		return
	}
	switch t.word {
	case "USER":
		if verb("CREATE", "ALTER", "DROP", "RENAME") {
			st.refuse(engine.RefuseUsers, "mariadb.transfer.refuse.users")
		}
	case "ROLE":
		switch {
		case verb("CREATE", "ALTER", "DROP", "RENAME"):
			st.refuse(engine.RefuseUsers, "mariadb.transfer.refuse.users")
		case isWord(prev[0], "SET"), isWord(prev[0], "DEFAULT") && isWord(prev[1], "SET"):
			st.refuse(engine.RefuseSwitch, "mariadb.transfer.refuse.switch")
		}
	case "PASSWORD":
		if isWord(prev[0], "SET") {
			st.refuse(engine.RefuseUsers, "mariadb.transfer.refuse.users")
		}
	case "STATEMENT":
		if isWord(prev[0], "SET") {
			st.refuse(engine.RefuseUnknown, "mariadb.transfer.refuse.setting")
		}
	case "DATABASE", "SCHEMA":
		// ALTER DATABASE as a statement of its own is classed (alterDatabase).
		if verb("CREATE", "DROP") || verb("ALTER") && len(st.tokens) != 1 {
			st.refuse(engine.RefuseOutside, "mariadb.transfer.refuse.outside")
		}
	case "SERVER":
		if verb("CREATE", "ALTER", "DROP") {
			st.refuse(engine.RefuseOutside, "mariadb.transfer.refuse.outside")
		}
	}
}

// nameText returns a name token's name: a word as written, a quoted name
// without its quotes.
func nameText(text string, t token) string {
	switch t.kind {
	case tokWord:
		return text[t.start:t.end]
	case tokQuoted:
		return unquoted(t)
	case tokString:
		return stringText(text, t)
	}
	return ""
}

// stringText returns a string token's value: its quotes taken off, a quote
// written twice and the server's escapes read ("String Literals").
func stringText(text string, t token) string {
	s := text[t.start:t.end]
	if len(s) < 2 {
		return ""
	}
	q, body := s[0], s[1:len(s)-1]
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c == '\\' && i+1 < len(body):
			i++
			switch body[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case 'b':
				b.WriteByte('\b')
			case 'Z':
				b.WriteByte(0x1a)
			case '%', '_':
				b.WriteByte('\\')
				b.WriteByte(body[i])
			default:
				b.WriteByte(body[i])
			}
		case c == q && i+1 < len(body) && body[i+1] == q:
			b.WriteByte(q)
			i++
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// finish classes a statement and counts it.
func (in *inspector) finish(st *fileStatement, text string) {
	v := view(st.tokens)
	if len(v) == 0 && st.refusal == nil {
		return
	}
	in.out.Statements++
	doubt := in.doubt
	c := in.classify(v, text)
	if c.label != "" {
		in.kinds[c.label]++
	}
	if doubt && st.refusal == nil && c.rule == "" && (v.word(0) != "SET" || runsCode(v)) {
		// After a setting restored in doubt, only plain settings may
		// follow, as at the end of mariadb-dump's file: the grammar the
		// server reads with (sql_mode=ORACLE, for one) could group other
		// statements otherwise.
		st.refuse(engine.RefuseEncoding, "mariadb.transfer.refuse.restore")
	}
	if !c.variables {
		in.taint(v, text)
	}
	if st.capped || runsCode(v) {
		clear(in.saved)
	}
	if st.refusal == nil && c.rule != "" {
		st.refuse(c.rule, c.reason)
	}
	if (v.word(0) == "INSERT" || v.word(0) == "REPLACE") && (st.ins == nil || !st.ins.ok()) {
		c.unknown = true
	}
	code := codeKind(v)
	if st.refusal == nil {
		switch {
		case code:
			in.out.Code++
		case c.unknown:
			in.out.Unknown++
		}
		if (code || c.unknown) && in.out.UnsureFrom == 0 {
			in.out.UnsureFrom = st.line
		}
	}
	if st.refusal != nil {
		st.refusal.Excerpt = excerptOf(text[st.start:])
		in.refuse(*st.refusal)
		return
	}
	if c.destructive {
		in.out.Destructive++
	}
	in.out.Rows += st.rows
}

// runsCode reports whether a statement may run code of the session's own,
// which could set a user variable: a trigger an insert, an update or a
// delete fires, a stored function a value, a default or a check calls, a
// procedure ("Triggers", "Stored Functions"). An event runs in a session of
// its own, whose variables are not this one's ("Events"). What does not run
// any: a SET whose values hold no parenthesis (no function, no query), the
// definition of a table without a query, of a view, a routine, a trigger,
// an event, a sequence or an index (a definition runs nothing of its body),
// DROP, RENAME, TRUNCATE (which fires no trigger: "TRUNCATE TABLE"), LOCK
// and UNLOCK TABLES, COMMIT, ALTER DATABASE, and a sequence's value set
// (SETVAL). Everything else may.
func runsCode(v view) bool {
	switch v.word(0) {
	case "SET":
		for i := range v {
			if v.other(i, "(") {
				return true
			}
		}
		return false
	case "DROP", "RENAME", "TRUNCATE", "LOCK", "UNLOCK", "COMMIT":
		return false
	case "DO", "SELECT":
		return v.word(1) != "SETVAL"
	case "CREATE":
		switch v.word(head(v).kind) {
		case "TABLE":
			return v.has("SELECT")
		case "VIEW", "PROCEDURE", "FUNCTION", "TRIGGER", "EVENT", "SEQUENCE", "INDEX":
			return false
		}
	case "ALTER":
		switch v.word(head(v).kind) {
		case "DATABASE", "SCHEMA":
			return false
		}
	}
	return true
}

// codeKind reports whether a statement defines code that can run while the
// file loads or later (engine.Inspection.Code): a procedure, a function, a
// trigger or an event (ALTER of one is refused as a statement the inspection
// does not class).
func codeKind(v view) bool {
	if v.word(0) != "CREATE" {
		return false
	}
	h := head(v)
	if h.kind < 0 {
		return false
	}
	switch v.word(h.kind) {
	case "PROCEDURE", "FUNCTION", "TRIGGER", "EVENT":
		return true
	}
	return false
}

// taint forgets what every user variable a statement names holds: the
// statement may set it. Every "@" that is not one of "@@" is taken for a
// variable's, also one that touches the name before it (SELECT@a:=...),
// which the server reads as a variable as well (only an account's "@"
// stands there, and forgetting a variable for it errs towards refusing).
func (in *inspector) taint(v view, text string) {
	for i := range v {
		if !anyVariable(v, i) {
			continue
		}
		if name, _ := variableName(v, text, i); name != "" {
			delete(in.saved, name)
		} else {
			clear(in.saved)
		}
	}
}

// userVariable reports whether the token at i is the "@" of a user variable:
// not one of the two of "@@", and not the "@" of an account (user@host),
// which touches the name before it.
func userVariable(v view, i int) bool {
	if !v.other(i, "@") || v.other(i-1, "@") || v.other(i+1, "@") {
		return false
	}
	if i > 0 && v[i-1].end == v[i].start && (v[i-1].kind == tokWord || v[i-1].kind == tokString || v[i-1].kind == tokQuoted) {
		return false
	}
	return true
}

// anyVariable reports whether the token at i is an "@" that is not one of
// "@@": a user variable's, or an account's (user@host).
func anyVariable(v view, i int) bool {
	return v.other(i, "@") && !v.other(i-1, "@") && !v.other(i+1, "@")
}

// variableName returns the name of the user variable whose "@" is at i, in
// lower case (the server compares them without case), and the position after
// it; "" where the name is not one token touching the "@" and ending where
// the server's name ends.
func variableName(v view, text string, i int) (string, int) {
	j := i + 1
	if j >= len(v) || v[j].start != v[i].end {
		return "", j
	}
	switch v[j].kind {
	case tokWord, tokQuoted, tokString:
	default:
		return "", j
	}
	if j+1 < len(v) && v[j+1].start == v[j].end && (isOther(v[j+1], ".") || v[j+1].kind == tokOther && v[j+1].word == "0") {
		return "", j + 1
	}
	return strings.ToLower(nameText(text, v[j])), j + 1
}

// class is what classify tells of a statement.
type class struct {
	label       string
	destructive bool
	rule        string
	reason      engine.Text
	// variables: the statement's user variables were followed (SET).
	variables bool
	// unknown: the statement is let through without being classed, outside
	// the closed grammar of plain statements (inspectclosed.go).
	unknown bool
}

func unknownClass(label string) class {
	return class{label: label, rule: engine.RefuseUnknown, reason: "mariadb.transfer.refuse.unknown"}
}

func refusedClass(label, rule string, reason engine.Text) class {
	return class{label: label, rule: rule, reason: reason}
}

// clientCommands are the client's named commands ("mariadb Command-Line
// Client", "mariadb Commands"), which it may run when a text starts with one.
var clientCommands = map[string]bool{
	"CHARSET": true, "CLEAR": true, "CONNECT": true, "DELIMITER": true, "EDIT": true, "EGO": true, "EXIT": true,
	"GO": true, "HELP": true, "NOPAGER": true, "NOTEE": true, "NOWARNING": true, "PAGER": true, "PRINT": true,
	"PROMPT": true, "QUIT": true, "REHASH": true, "SANDBOX": true, "SOURCE": true, "STATUS": true, "SYSTEM": true,
	"TEE": true, "WARNINGS": true,
}

// kindWords are the kinds of object a label names.
var kindWords = map[string]bool{
	"TABLE": true, "VIEW": true, "FUNCTION": true, "PROCEDURE": true, "TRIGGER": true, "EVENT": true, "INDEX": true,
	"SEQUENCE": true, "DATABASE": true, "SCHEMA": true, "USER": true, "ROLE": true, "SERVER": true,
}

// classify classes one statement by the allow-list.
func (in *inspector) classify(v view, text string) class {
	switch w := v.word(0); w {
	case "":
		return unknownClass("")
	case "SET":
		return in.setStatement(v, text)
	case "CREATE":
		return in.createStatement(v, text)
	case "ALTER":
		return in.alterStatement(v, text)
	case "DROP":
		return in.dropStatement(v, text)
	case "INSERT", "REPLACE":
		i := 1
		for {
			switch v.word(i) {
			case "LOW_PRIORITY", "DELAYED", "HIGH_PRIORITY", "IGNORE":
				i++
				continue
			case "INTO":
				i++
			}
			break
		}
		return in.target(class{label: w}, v, text, i)
	case "UPDATE":
		i := 1
		for v.word(i) == "LOW_PRIORITY" || v.word(i) == "IGNORE" {
			i++
		}
		c := class{label: w, destructive: !condition(v), unknown: true}
		j, rule := in.ownName(v, text, i)
		if rule != "" {
			return refusedClass(w, rule, reasonOf(rule))
		}
		if v.word(j) == "AS" {
			j++
		}
		if v.name(j) && v.word(j) != "SET" {
			j++
		}
		if v.word(j) != "SET" {
			return unknownClass(w)
		}
		return c
	case "DELETE":
		i := 1
		for v.word(i) == "LOW_PRIORITY" || v.word(i) == "QUICK" || v.word(i) == "IGNORE" {
			i++
		}
		if v.word(i) != "FROM" {
			return unknownClass(w)
		}
		j, rule := in.ownName(v, text, i+1)
		if rule != "" {
			return refusedClass(w, rule, reasonOf(rule))
		}
		switch v.word(j) {
		case "WHERE", "ORDER", "LIMIT", "RETURNING", "PARTITION":
		default:
			if j < len(v) {
				return unknownClass(w)
			}
		}
		return class{label: w, destructive: !condition(v), unknown: true}
	case "TRUNCATE":
		i := 1
		if v.word(i) == "TABLE" {
			i++
		}
		j, rule := in.ownName(v, text, i)
		if rule != "" {
			return refusedClass(w, rule, reasonOf(rule))
		}
		if j != len(v) {
			return unknownClass(w)
		}
		return class{label: w, destructive: true, unknown: true}
	case "RENAME":
		if t := v.word(1); t != "TABLE" && t != "TABLES" {
			return unknownClass(w)
		}
		label := "RENAME TABLE"
		for _, seg := range v.segments(2) {
			j, rule := in.ownName(seg, text, 0)
			if rule != "" {
				return refusedClass(label, rule, reasonOf(rule))
			}
			if seg.word(j) != "TO" {
				return unknownClass(label)
			}
			k, rule := in.ownName(seg, text, j+1)
			if rule != "" {
				return refusedClass(label, rule, reasonOf(rule))
			}
			if k != len(seg) {
				return unknownClass(label)
			}
		}
		return class{label: label}
	case "LOCK":
		if t := v.word(1); t != "TABLES" && t != "TABLE" {
			return unknownClass(w)
		}
		label := "LOCK TABLES"
		for _, seg := range v.segments(2) {
			j, rule := in.ownName(seg, text, 0)
			if rule != "" {
				return refusedClass(label, rule, reasonOf(rule))
			}
			for ; j < len(seg); j++ {
				if seg[j].kind != tokWord && seg[j].kind != tokQuoted {
					return unknownClass(label)
				}
			}
		}
		return class{label: label}
	case "UNLOCK":
		if t := v.word(1); (t != "TABLES" && t != "TABLE") || len(v) != 2 {
			return unknownClass(w)
		}
		return class{label: "UNLOCK TABLES"}
	case "SELECT", "DO":
		// DO SETVAL(sequence, ...), as mariadb-dump 11.8 writes a sequence's
		// value, and SELECT SETVAL(...), as older ones write it ("SETVAL";
		// the lab's 11.8.9 wrote DO).
		label := w + " SETVAL"
		if v.word(1) != "SETVAL" || !v.other(2, "(") || !v.other(len(v)-1, ")") {
			return unknownClass(w)
		}
		depth := 0
		for i := 2; i < len(v); i++ {
			switch {
			case isOther(v[i], "("):
				depth++
			case isOther(v[i], ")"):
				depth--
				if depth == 0 && i != len(v)-1 {
					return unknownClass(label)
				}
			}
		}
		return in.target(class{label: label, unknown: !setvalShape(v)}, v[:len(v)-1], text, 3)
	case "COMMIT":
		if len(v) == 1 || len(v) == 2 && v.word(1) == "WORK" {
			return class{label: w}
		}
		return unknownClass(w)
	case "USE":
		return refusedClass(w, engine.RefuseSwitch, "mariadb.transfer.refuse.switch")
	case "GRANT", "REVOKE", "CALL", "LOAD", "HANDLER", "FLUSH", "BINLOG", "START", "BEGIN", "ROLLBACK",
		"SAVEPOINT", "RELEASE", "XA", "ANALYZE", "OPTIMIZE", "REPAIR", "CHECK", "WITH", "VALUES", "TABLE", "SHOW":
		return unknownClass(w)
	default:
		if clientCommands[w] {
			return refusedClass("", engine.RefuseClientCommand, "mariadb.transfer.refuse.command")
		}
		return unknownClass("")
	}
}

// reasonOf is the reason of a refusal of a name (ownName).
func reasonOf(rule string) engine.Text {
	if rule == engine.RefuseOutside {
		return "mariadb.transfer.refuse.outside"
	}
	return "mariadb.transfer.refuse.unknown"
}

// target checks the name at i of a statement whose kind is known: what
// follows the name is the server's to read.
func (in *inspector) target(c class, v view, text string, i int) class {
	_, rule := in.ownName(v, text, i)
	if rule != "" {
		return refusedClass(c.label, rule, reasonOf(rule))
	}
	return c
}

// ownName reads [IF [NOT] EXISTS] name[.name] at i: a name qualified by a
// database other than the import's acts outside it. It returns the position
// after the name and "" or a rule.
func (in *inspector) ownName(v view, text string, i int) (int, string) {
	if v.word(i) == "IF" {
		if v.word(i+1) == "NOT" {
			i++
		}
		if v.word(i+1) != "EXISTS" {
			return i, engine.RefuseUnknown
		}
		i += 2
	}
	if !v.name(i) {
		return i, engine.RefuseUnknown
	}
	if v.other(i+1, ".") {
		if !v.name(i + 2) {
			return i, engine.RefuseUnknown
		}
		if nameText(text, v[i]) != in.set.database {
			return i, engine.RefuseOutside
		}
		return i + 3, ""
	}
	return i + 1, ""
}

// names checks a list of names separated by commas from i on.
func (in *inspector) names(c class, v view, text string, i int) class {
	for {
		j, rule := in.ownName(v, text, i)
		if rule != "" {
			return refusedClass(c.label, rule, reasonOf(rule))
		}
		switch {
		case j >= len(v):
			return c
		case v.other(j, ","):
			i = j + 1
		case v.word(j) == "RESTRICT" || v.word(j) == "CASCADE":
			if j != len(v)-1 {
				return unknownClass(c.label)
			}
			return c
		default:
			return unknownClass(c.label)
		}
	}
}

// createStatement classes CREATE.
func (in *inspector) createStatement(v view, text string) class {
	h := head(v)
	if h.kind < 0 {
		return unknownClass("CREATE")
	}
	kind := v.word(h.kind)
	label := "CREATE"
	if kindWords[kind] {
		label += " " + kind
	}
	c := class{label: label, destructive: h.replace}
	switch kind {
	case "TABLE", "VIEW", "INDEX":
		// CREATE TABLE ... SELECT runs its query now ("CREATE TABLE").
		c.unknown = !plainCalls(v) || kind == "TABLE" && v.has("SELECT")
	}
	if h.definer && !in.ownDefiner(v, text, h.kind) {
		return refusedClass(label, engine.RefuseDefiner, "mariadb.transfer.refuse.definer")
	}
	name := h.kind + 1
	switch kind {
	case "TABLE", "SEQUENCE":
		if r := tableOptions(v); r != "" {
			return refusedClass(label, r, reasonOf(r))
		}
		return in.target(c, v, text, name)
	case "VIEW":
		return in.target(c, v, text, name)
	case "FUNCTION", "PROCEDURE", "TRIGGER", "EVENT":
		if bodyEncoding(v) {
			return refusedClass(label, engine.RefuseEncoding, "mariadb.transfer.refuse.encoding")
		}
		c = in.target(c, v, text, name)
		if c.rule == "" && kind == "TRIGGER" {
			if on := v.top(name, "ON"); on >= 0 {
				c = in.target(c, v, text, on+1)
			} else {
				return unknownClass(label)
			}
		}
		return c
	case "INDEX":
		on := v.top(name, "ON")
		if on < 0 {
			return unknownClass(label)
		}
		return in.target(c, v, text, on+1)
	case "DATABASE", "SCHEMA", "SERVER":
		return refusedClass(label, engine.RefuseOutside, "mariadb.transfer.refuse.outside")
	case "USER", "ROLE":
		return refusedClass(label, engine.RefuseUsers, "mariadb.transfer.refuse.users")
	}
	return unknownClass(label)
}

// tableOptions refuses what a table's definition may reach beyond the
// database: the options of reaching, an engine not on tableEngines, the
// options of the CONNECT engine (classify.go).
func tableOptions(v view) string {
	if v.has(reaching...) || !engines(v) || connectOption(v) {
		return engine.RefuseOutside
	}
	return ""
}

// bodyEncoding reports whether a definition's body changes how the server
// reads the rest of the file when it runs (a trigger fires while rows load):
// character_set_client, SET NAMES, SET CHARACTER SET, sql_mode.
func bodyEncoding(v view) bool {
	for i := range v {
		switch v.word(i) {
		case "CHARACTER_SET_CLIENT", "SQL_MODE":
			return true
		case "SET":
			switch v.word(i + 1) {
			case "NAMES", "CHARSET":
				return true
			case "CHARACTER":
				if v.word(i+2) == "SET" {
					return true
				}
			}
		}
	}
	return false
}

// ownDefiner reports whether the DEFINER before position kind names the
// session's own account: CURRENT_USER, CURRENT_USER(), or the account
// CURRENT_USER() names (user names compare with case, host names without:
// "Account Names").
func (in *inspector) ownDefiner(v view, text string, kind int) bool {
	i := -1
	for j := 1; j < kind; j++ {
		if v.word(j) == "DEFINER" && v.other(j+1, "=") {
			i = j + 2
			break
		}
	}
	if i < 0 {
		return false
	}
	end := v.account(i)
	if end < 0 {
		return false
	}
	if v.word(i) == "CURRENT_USER" {
		return true
	}
	user, host := nameText(text, v[i]), "%"
	if end > i+1 {
		var b strings.Builder
		for j := i + 2; j < end; j++ {
			if v[j].kind == tokOther {
				b.WriteString(text[v[j].start:v[j].end])
			} else {
				b.WriteString(nameText(text, v[j]))
			}
		}
		host = b.String()
	}
	at := strings.LastIndexByte(in.set.account, '@')
	if at < 0 {
		return false
	}
	return user == in.set.account[:at] && strings.EqualFold(host, in.set.account[at+1:])
}

// alterStatement classes ALTER.
func (in *inspector) alterStatement(v view, text string) class {
	h := head(v)
	if h.kind < 0 {
		return unknownClass("ALTER")
	}
	kind := v.word(h.kind)
	label := "ALTER"
	if kindWords[kind] {
		label += " " + kind
	}
	if h.definer && !in.ownDefiner(v, text, h.kind) {
		return refusedClass(label, engine.RefuseDefiner, "mariadb.transfer.refuse.definer")
	}
	name := h.kind + 1
	switch kind {
	case "TABLE", "SEQUENCE":
		if r := tableOptions(v); r != "" {
			return refusedClass(label, r, reasonOf(r))
		}
		c := class{label: label, unknown: !plainCalls(v)}
		j, rule := in.ownName(v, text, name)
		if rule != "" {
			return refusedClass(label, rule, reasonOf(rule))
		}
		for _, seg := range v.segments(j) {
			switch seg.word(0) {
			case "DROP":
				c.destructive = true
			case "RENAME":
				k := 1
				switch seg.word(1) {
				case "COLUMN", "INDEX", "KEY", "CONSTRAINT":
					continue
				case "TO", "AS":
					k = 2
				}
				if _, rule := in.ownName(seg, text, k); rule != "" {
					return refusedClass(label, rule, reasonOf(rule))
				}
			}
		}
		return c
	case "VIEW":
		// ALTER VIEW makes the view again, its definer the account that
		// runs it unless DEFINER names one ("ALTER VIEW").
		return in.target(class{label: label, unknown: !plainCalls(v)}, v, text, name)
	case "DATABASE", "SCHEMA":
		return in.alterDatabase(label, v, text, name)
	case "SERVER":
		return refusedClass(label, engine.RefuseOutside, "mariadb.transfer.refuse.outside")
	case "USER", "ROLE":
		return refusedClass(label, engine.RefuseUsers, "mariadb.transfer.refuse.users")
	}
	return unknownClass(label)
}

// alterDatabase takes ALTER DATABASE of the import's database that sets its
// character set, collation or comment only, as mariadb-dump writes around a
// routine made under another collation.
func (in *inspector) alterDatabase(label string, v view, text string, i int) class {
	outside := refusedClass(label, engine.RefuseOutside, "mariadb.transfer.refuse.outside")
	switch v.word(i) {
	case "DEFAULT", "CHARACTER", "CHARSET", "COLLATE", "COMMENT":
	default:
		if !v.name(i) || nameText(text, v[i]) != in.set.database {
			return outside
		}
		i++
	}
	options := 0
	for i < len(v) {
		if v.word(i) == "DEFAULT" {
			i++
		}
		switch {
		case v.word(i) == "CHARACTER" && v.word(i+1) == "SET":
			i += 2
		case v.word(i) == "CHARSET", v.word(i) == "COLLATE", v.word(i) == "COMMENT":
			i++
		default:
			return outside
		}
		if v.other(i, "=") {
			i++
		}
		if i >= len(v) || (v[i].kind != tokWord && v[i].kind != tokString && v[i].kind != tokQuoted) {
			return outside
		}
		i++
		options++
	}
	if options == 0 {
		return outside
	}
	return class{label: label}
}

// dropStatement classes DROP.
func (in *inspector) dropStatement(v view, text string) class {
	i := 1
	if v.word(i) == "TEMPORARY" {
		i++
	}
	kind := v.word(i)
	label := "DROP"
	if kindWords[kind] {
		label += " " + kind
	}
	c := class{label: label, destructive: true}
	switch kind {
	case "TABLE", "TABLES", "VIEW", "SEQUENCE":
		return in.names(c, v, text, i+1)
	case "FUNCTION", "PROCEDURE", "TRIGGER", "EVENT":
		j, rule := in.ownName(v, text, i+1)
		if rule != "" {
			return refusedClass(label, rule, reasonOf(rule))
		}
		if j != len(v) {
			return unknownClass(label)
		}
		return c
	case "INDEX":
		on := v.top(i+1, "ON")
		if on < 0 {
			return unknownClass(label)
		}
		return in.target(c, v, text, on+1)
	case "DATABASE", "SCHEMA", "SERVER":
		return refusedClass(label, engine.RefuseOutside, "mariadb.transfer.refuse.outside")
	case "USER", "ROLE":
		return refusedClass(label, engine.RefuseUsers, "mariadb.transfer.refuse.users")
	}
	return unknownClass(label)
}

// The settings a file may set, beside the reading ones below: what
// mariadb-dump writes ("mariadb-dump", the head and the foot of its file, and
// around each routine, trigger and event), none of which changes how the
// server or the client reads the file.
var plainSettings = map[string]bool{
	"character_set_results": true, "character_set_connection": true, "collation_connection": true,
	"time_zone": true, "unique_checks": true, "foreign_key_checks": true, "sql_notes": true,
	"note_verbosity": true, "autocommit": true,
}

// utf8Family reports whether a character set reads text as this file does
// (withCharset).
func utf8Family(name string) bool {
	switch strings.ToLower(name) {
	case "utf8mb4", "utf8mb3", "utf8":
		return true
	}
	return false
}

// setStatement classes SET: each assignment of a list ("SET"), in order.
func (in *inspector) setStatement(v view, text string) class {
	c := class{label: "SET", variables: true}
	bad := func(rule string, reason engine.Text) class {
		in.taint(v, text)
		return refusedClass("SET", rule, reason)
	}
	i := 1
	for {
		if w := v.word(i); w == "SESSION" || w == "LOCAL" {
			i++
		}
		target, user := "", ""
		switch {
		case v.other(i, "@") && v.other(i+1, "@"):
			j := i + 2
			if w := v.word(j); (w == "SESSION" || w == "LOCAL") && v.other(j+1, ".") {
				j += 2
			}
			if v.word(j) == "" {
				return bad(engine.RefuseUnknown, "mariadb.transfer.refuse.setting")
			}
			target, i = strings.ToLower(v.word(j)), j+1
		case userVariable(v, i):
			name, j := variableName(v, text, i)
			if name == "" {
				return bad(engine.RefuseUnknown, "mariadb.transfer.refuse.setting")
			}
			user, i = name, j
		case v.word(i) == "NAMES", v.word(i) == "CHARSET", v.word(i) == "CHARACTER" && v.word(i+1) == "SET":
			if v.word(i) == "CHARACTER" {
				i++
			}
			i++
			if i >= len(v) || !utf8Family(nameText(text, v[i])) {
				return bad(engine.RefuseEncoding, "mariadb.transfer.refuse.encoding")
			}
			i++
			if v.word(i) == "COLLATE" && i+1 < len(v) {
				i += 2
			}
			if i < len(v) && !v.other(i, ",") {
				return bad(engine.RefuseUnknown, "mariadb.transfer.refuse.setting")
			}
			if i >= len(v) {
				return c
			}
			i++
			continue
		case v.word(i) != "":
			target, i = strings.ToLower(v.word(i)), i+1
		default:
			return bad(engine.RefuseUnknown, "mariadb.transfer.refuse.setting")
		}
		switch {
		case v.other(i, "="):
			i++
		case v.other(i, ":") && v.other(i+1, "=") && v[i].end == v[i+1].start:
			i += 2
		default:
			return bad(engine.RefuseUnknown, "mariadb.transfer.refuse.setting")
		}
		end := i
		for depth := 0; end < len(v); end++ {
			if isOther(v[end], "(") {
				depth++
			} else if isOther(v[end], ")") && depth > 0 {
				depth--
			} else if depth == 0 && isOther(v[end], ",") {
				break
			}
		}
		value := v[i:end]
		if user != "" {
			// @name = @@setting saves the setting's value; any other value
			// leaves the variable holding something else.
			for j := range value {
				if anyVariable(value, j) {
					if name, _ := variableName(value, text, j); name != "" {
						delete(in.saved, name)
					} else {
						clear(in.saved)
					}
				}
			}
			if setting := settingOf(value); setting != "" {
				in.saved[user] = setting
			} else {
				delete(in.saved, user)
			}
		} else if rule, reason := in.setting(target, value, text); rule != "" {
			return bad(rule, reason)
		}
		if end >= len(v) {
			return c
		}
		i = end + 1
	}
}

// settingOf returns the setting a value reads alone, @@[SESSION.|LOCAL.]name,
// in lower case, or "".
func settingOf(value view) string {
	if !value.other(0, "@") || !value.other(1, "@") {
		return ""
	}
	j := 2
	if w := value.word(j); (w == "SESSION" || w == "LOCAL") && value.other(j+1, ".") {
		j += 2
	}
	if value.word(j) == "" || j+1 != len(value) {
		return ""
	}
	return strings.ToLower(value.word(j))
}

// setting checks the value given to a setting.
func (in *inspector) setting(target string, value view, text string) (string, engine.Text) {
	// restored: the value is a user variable, alone, as mariadb-dump writes
	// the restore of a setting it saved (SET sql_mode = @saved_sql_mode).
	// When the variable holds what the same setting held, as the
	// inspection followed it, the setting is back to a value the
	// inspection read (every value of a reading setting it lets pass reads
	// the file as it does). When it cannot be sure (a statement named the
	// variable, or ran code that could have set it: an insert that fires a
	// trigger, mariadb-dump's own restores at the file's end after the
	// rows), the setting may hold anything from then on, and every byte
	// after it must read alike under any value (doubt, neutral).
	restored := func() bool {
		if len(value) != 2 || !userVariable(value, 0) {
			return false
		}
		name, _ := variableName(value, text, 0)
		if name == "" {
			return false
		}
		if in.saved[name] != target {
			in.doubt = true
		}
		return true
	}
	single := len(value) == 1 && (value[0].kind == tokWord || value[0].kind == tokString || value[0].kind == tokQuoted ||
		value[0].kind == tokOther && value[0].word == "0")
	switch {
	case target == "character_set_client":
		if restored() || single && value[0].kind != tokOther && utf8Family(nameText(text, value[0])) {
			return "", ""
		}
		return engine.RefuseEncoding, "mariadb.transfer.refuse.encoding"
	case target == "sql_mode":
		if restored() || single && value[0].kind == tokString && plainModes(stringText(text, value[0])) {
			return "", ""
		}
		return engine.RefuseEncoding, "mariadb.transfer.refuse.encoding"
	case plainSettings[target]:
		if single || len(value) == 2 && userVariable(value, 0) && value[1].start == value[0].end {
			if len(value) == 2 {
				if name, _ := variableName(value, text, 0); name == "" {
					return engine.RefuseUnknown, "mariadb.transfer.refuse.setting"
				}
			}
			return "", ""
		}
		return engine.RefuseUnknown, "mariadb.transfer.refuse.setting"
	}
	return engine.RefuseUnknown, "mariadb.transfer.refuse.setting"
}

// plainModes reports whether every mode of a value of sql_mode is known and
// leaves the reading of strings and names as the inspection reads them.
func plainModes(value string) bool {
	m := modeOf(value)
	return !m.opaque && !m.ansiQuotes && m.backslashes
}

// excerptOf is the start of a statement for its refusal: at most
// engine.RefusalExcerpt bytes, cut at the start of a character, every byte
// below a space shown as a space.
func excerptOf(s string) string {
	if len(s) > 4*engine.RefusalExcerpt {
		s = s[:4*engine.RefusalExcerpt]
	}
	s = strings.ToValidUTF8(s, "�")
	b := []byte(s)
	for i, c := range b {
		if c < ' ' || c == 0x7f {
			b[i] = ' '
		}
	}
	s = strings.TrimSpace(string(b))
	if len(s) > engine.RefusalExcerpt {
		s = s[:engine.RefusalExcerpt]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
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
