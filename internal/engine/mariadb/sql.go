package mariadb

import (
	"strings"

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
//     the content, and it is read here as code. The server keeps one mark, "in
//     an executed comment", not a count (sql_lex.cc, in_comment): an opener
//     inside an open executed comment sets the mark again, and the first "*/"
//     clears it, so the next "*/" is a "*" followed by whatever comes after
//     it. A plain comment inside one ends at its own "*/" and leaves the mark
//     as it was; an opener inside a plain comment is part of that comment.
//     Checked on the lab's MariaDB 11.8: SELECT 2 /*! /*! */ */* + 5 */ 3
//     gives 6 (TestExecutedCommentsPairAsTheServerPairsThem); the second
//     review's C2 hid a WHERE that way, when this file still counted. A
//     statement that holds an opener inside an open executed comment, or that
//     ends inside one, is classed unknown besides.
//     With a version number the server runs the content or skips it as a
//     comment by rules of its own: MariaDB 11.8 runs /*!50699, skips /*!50700
//     to /*!99999 as MySQL's, and skips a /*M! version above its own; a
//     skipped one may hold one comment of its own, and a skipped one inside an
//     executed one leaves the mark (all checked on the lab's MariaDB 11.8);
//     MySQL reads /*M! as a plain comment. Neither reading can be relied on,
//     so a statement holding a versioned executed comment, or any /*M!, is
//     classed unknown.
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
// character set other than utf8mb4, utf8mb3 (and its old name utf8), every
// statement is classed unknown (withCharset).

// mode is what the connection's settings change about reading a statement.
type mode struct {
	backslashes bool // a backslash escapes inside a string
	ansiQuotes  bool // a double quote quotes a name
	brackets    bool // [ and ] quote a name (MSSQL)
	// opaque: the engine reads another language, or the text in another
	// character set, and every statement is classed unknown.
	opaque bool
	// systemDB: the connection's default database is one of the server's
	// own (systemDatabase), so an unqualified name reaches it
	// (systemObjects).
	systemDB bool
}

// systemDatabase reports whether a database is one of the server's own, whose
// tables hold the accounts and rights (mysql), the server's instrumentation and
// its switches (performance_schema, whose setup tables any holder of UPDATE may
// change for every session), and routines that change those switches (sys):
// "The mysql Database Tables", "Performance Schema", "Sys Schema" (MariaDB);
// "The mysql System Schema", "MySQL Performance Schema", "MySQL sys Schema"
// (MySQL), and information_schema, the views over the server's own
// dictionary. A statement that changes anything and names them asks
// (systemObjects). Names of databases compare without case here, which may
// only ask more often (lower_case_table_names).
func systemDatabase(name string) bool {
	switch strings.ToLower(name) {
	case "mysql", "performance_schema", "sys", "information_schema":
		return true
	}
	return false
}

// inDatabase narrows a mode by the connection's default database, DATABASE().
func (m mode) inDatabase(name string) mode {
	m.systemDB = systemDatabase(name)
	return m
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

// withCharset narrows a mode by the connection's @@character_set_client. Only a
// character set whose reading this file has been proven to share stays
// readable: utf8mb4, and utf8mb3 with its old name utf8. Under any other one,
// latin1 and ascii included, every statement is unknown; the person can still
// run anything after confirming.
//
// The server cuts a text into words by the character set the client says it
// writes in, character_set_client: the lexer (sql/sql_lex.cc, Lex_input_stream)
// reads by thd->charset(), which is that variable ("Setting Character Sets and
// Collations", "character_set_client"). In a single-byte character set the
// server takes some bytes from 0x80 up as white space; this file takes every
// such byte as part of a name (isWordStart). The third review of 4 December
// 2026 (its C1) found that under latin1 the server reads the byte 0xA0 as white
// space, so that the second byte of a UTF-8 character such as U+0120 (C4 A0)
// ended a name: ALTER TABLE t COMMENT='x' o=xĠENGINE=BLACKHOLE emptied a table,
// SELECT 1 xĠINTO OUTFILE wrote a file and GRANT ... TO userĠIDENTIFIED BY made
// an account, each read here as one name. In a multi-byte character set such as
// gbk, big5, sjis, cp932 or gb18030 the second byte of a character may be a
// backslash or a quote, with the same effect ("Supported Character Sets and
// Collations").
//
// character_set_connection and collation_connection do not change how a text
// is cut: the server converts string literals to them after reading. An
// introducer (_latin1'...') names the character set of one literal, which is
// still read by character_set_client and converted afterwards ("Character Set
// Introducers"): _big5'é' AS a, 'b' AS q, which big5 would read as two
// columns (A9 5C is one big5 character), is refused, the backslash escaping
// the quote as under utf8mb4.
//
// Probed on the lab's MariaDB 11.8 on 4 December 2026 (TestOnlyUTF8IsRead,
// review3_test.go). The bytes 80 to FF that a character set of one byte reads
// as white space: A0 under dec8, latin1, latin2, hebrew, greek, cp1250,
// latin5, armscii8, latin7 and geostd8; FF under cp866, keybcs2 and cp852;
// none under the others. Every character from U+0080 to U+FFFF but the
// surrogates (63,360) in a name, x<c>y: under utf8mb4, under utf8mb3, and
// under utf8mb4 with latin1 as the connection's character set, the server
// names the column with the whole name, as this file reads it, and none of
// them stands for white space ('z'<c>AS q never names a column q); four
// characters beyond U+FFFF (U+10000, U+1F600, U+10FFFD, U+E0001) are refused
// in a name ("Identifier Names": U+0080 to U+FFFF only), which runs nothing.
func (m mode) withCharset(charset string) mode {
	switch strings.ToLower(charset) {
	case "utf8mb4", "utf8mb3", "utf8":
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
	// opener marks the opening marker of an executed comment; a tokMarker
	// without it is the closing "*/".
	opener bool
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
// server reads there, and this file does not, is a word the classes never see.
// The fourth review of 4 December 2026 (its C1) found that MariaDB reads a
// decimal or a float directly followed by letters as the number and then a
// word (sql_lex.cc, MY_LEX_NUMBER_IDENT, MY_LEX_INT_OR_REAL, MY_LEX_REAL):
// SELECT 1.5abc, .5def, 1e5jkl names three columns abc, def and jkl, and ALTER
// TABLE t AUTO_INCREMENT=1e1ENGINE=BLACKHOLE emptied a table that this file
// read as a change of structure, its ENGINE swallowed into the number. Every
// pair of tokens that can touch is listed here, with what this file does
// (checked on the lab's MariaDB 11.8, TestTouchingTokensAsTheServerReadsThem):
//
//   - A number and what follows it. A number is read here as the server reads
//     it (numberEnd): digits, a fraction after one point, an exponent with an
//     optional sign, 0x hexadecimal and 0b binary digits (lower-case x and b
//     only). Digits directly followed by a letter, "_" or "$" are one name for
//     the server (1abc, 0x1Fmno, 0X1F, 1e, 1e+x) and asked about here. A
//     number directly followed by a letter, a digit, "_", "$", a byte from
//     0x80 up, ".", "@" or a quote of any kind asks: 1.5INTO, .5def, 1e5jkl,
//     1'x' (an alias), 1.5.6, 1..2. Inside the name that follows "@" or "@@"
//     the server reads letters, digits, ".", "_", "$" and bytes from 0x80 up
//     as one name (MY_LEX_HOSTNAME, MY_LEX_IDENT_OR_KEYWORD: @v.zq, @1e5zq,
//     @véq, u@127.0.0.1), and a number there is a part of that name.
//   - A word and a quote. A word directly followed by a quote asks, except the
//     prefixes the server documents ("String Literals", "Hexadecimal
//     Literals", "Bit-Value Literals", "Character Set Introducers"): N'...'
//     and _charset'...' are read as a word and a string, as the server reads
//     them (a string with escapes); X'...' and B'...' are read as one token of
//     hexadecimal or binary digits only, as the server reads them
//     (MY_LEX_IDENT_OR_HEX, MY_LEX_IDENT_OR_BIN), and any other character
//     before the closing quote asks (the server refuses it).
//   - A string or a quoted name and what follows it. A string or a quoted name
//     directly followed by a letter, a digit, "_", "$", a byte from 0x80 up or
//     another quote asks: 'a'INTO, 'a'"b", `a`b. A doubled quote inside one
//     ('a''b') is part of it.
//   - A word and a number cannot touch: digits are part of a word. A point and
//     a number: after a name and a point the server reads digits as a name
//     (t.1e1x is the name 1e1x, MY_LEX_IDENT_SEP); a point that starts a number
//     (.5) is read here as a point and the number after it, whose end is
//     checked as above.
//   - "@" and "@@" and the name after them: as above; a quote after them
//     (@'q', @`q`) starts a string or a quoted name, checked as above.

// Every byte, outside strings, quoted names and comments, where a token
// begins, is read here only if it is on the list below; any other byte makes
// the statement unknown (the fifth review of 4 December 2026, its C1: MariaDB
// reads \N as NULL, so SELECT 7, \NINTO @a, @b set two variables and SELECT
// \NINTO OUTFILE wrote a file, while this file read a backslash and a word
// NINTO). The list follows the server's lexer, sql_lex.cc of MariaDB 11.8:
// init_state_maps gives each byte its first state, and lex_one_token says what
// each state reads. Under utf8mb4 and utf8mb3, the only character sets under
// which a statement is classed (withCharset):
//
//   - 0x09 to 0x0D and 0x20 (my_isspace, MY_LEX_SKIP): white space.
//   - A to Z, a to z, "_" and every byte from 0x80 up (my_isalpha,
//     is_multi_byte_ident, MY_LEX_IDENT): a name or a word (isWordStart); x,
//     X, b, B, n and N may start a literal with a prefix (MY_LEX_IDENT_OR_HEX,
//     MY_LEX_IDENT_OR_BIN, MY_LEX_IDENT_OR_NCHAR), and "_" an introducer
//     (prefixed).
//   - "$" (MY_LEX_IDENT): the start of a name for MariaDB 11.8, deprecated
//     there by MySQL 8.0. A name that starts with "$" asks; inside a name "$"
//     is part of it, as for the server.
//   - 0 to 9 (MY_LEX_NUMBER_IDENT): a number, or a name that starts with
//     digits (numberEnd).
//   - "'" (MY_LEX_STRING), the double quote (MY_LEX_STRING_OR_DELIMITER) and
//     "`" (MY_LEX_USER_VARIABLE_DELIMITER): a string or a quoted name.
//   - "#" (MY_LEX_COMMENT): a comment to the end of the line, always.
//   - The bytes of punctuation, each read here as a token of one byte, which
//     the server reads as one byte or as the first of an operator made of
//     punctuation only: "!", "=" and ">" (MY_LEX_CMP_OP: != >= >> =>), "<"
//     (MY_LEX_LONG_CMP_OP: <= <> << <=>), "&" and "|" (MY_LEX_BOOL: && ||),
//     ":" (MY_LEX_SET_VAR: :=), "%", "(", ")", "+", "^" and "~" (MY_LEX_CHAR,
//     one byte), "," (MY_LEX_COMMA), ";" (MY_LEX_SEMICOLON), "."
//     (MY_LEX_REAL_OR_POINT: a point, or a number such as .5, whose end is
//     checked as a number's), "-" (MY_LEX_MINUS_OR_COMMENT: a minus, or "--"
//     and a space or a control byte starting a comment, skip), "/"
//     (MY_LEX_LONG_COMMENT: a slash, or "/*", "/*!" and "/*M!" opening a
//     comment, skip and next), "*" (MY_LEX_END_LONG_COMMENT: a star, or the
//     end of an executed comment), "@" (MY_LEX_USER_END: the name after it is
//     read as the server reads it, next).
//
// The operators of more than one byte (!=, >=, <=, <>, <=>, <<, >>, &&, ||,
// :=, =>, and "->" and "->>", which MySQL reads as operators) are made of
// bytes of punctuation only: read byte by byte here they neither hide a word
// nor make one, since each of their bytes ends a word and starts none. ".."
// is two points for the server as here.
//
// Not on the list, and asked about wherever they stand outside strings,
// quoted names and comments: the backslash (MY_LEX_ESCAPE: \N is NULL, the N
// taken from the word after it), "?" (MY_LEX_PLACEHOLDER: a parameter of a
// prepared statement), "[" and "]" (a quoted name under MSSQL, under which
// every statement is unknown anyway), "{" and "}" (the ODBC escape, { word
// expression }), the control bytes 0x01 to 0x08, 0x0E to 0x1F and 0x7F
// (MY_LEX_CHAR), and 0x00 (MY_LEX_EOL; classifyText refuses it besides). The
// list is held to the server's own reading by TestEveryByteAsTheServerReadsIt
// (review5_test.go): every byte, and every pair of bytes of ASCII
// punctuation, directly before a word and between two words.
//
// "/*+" opens a plain comment for MariaDB 11.8, which does not read optimizer
// hints in that form, and here (checked on the lab's 11.8 by the same test).

// punctuation are the bytes of punctuation read here as a token of one byte
// (the list above).
const punctuation = "!%&()*+,-./:;<=>@^|~"

// isPunctuation reports whether a byte is on the list of punctuation.
func isPunctuation(c byte) bool {
	return c != 0 && strings.IndexByte(punctuation, c) >= 0
}

// isWordStart takes every byte from 0x80 up as part of a name: so the server
// reads a UTF-8 text under utf8mb4 and utf8mb3, the only character sets under
// which a statement is classed (withCharset).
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
	exec bool // an executed comment is open: the server's mark, not a count
	// delim is the client's delimiter while it is not ";": a word or a
	// number ends where it begins.
	delim string
	// name is where the name the server reads after "@" or "@@" ends: a
	// number before it is a part of that name.
	name int
}

// isQuote reports whether a byte starts a string or a quoted name.
func (l *lexer) isQuote(c byte) bool {
	return c == '\'' || c == '"' || c == '`' || (l.m.brackets && c == '[')
}

// touches reports whether the byte at j would be read by the server as part
// of, or as the start of, a word, a number, a string or a quoted name directly
// after the token that ends at j: letters, digits, "_", "$", bytes from 0x80
// up and quotes; after a number also "." and "@" (touching).
func (l *lexer) touches(j int, number bool) bool {
	if j >= len(l.s) || l.atDelim(j) {
		return false
	}
	c := l.s[j]
	return isWordPart(c) || l.isQuote(c) || (number && (c == '.' || c == '@'))
}

// numberEnd returns where the number that starts at i ends as the server reads
// it (sql_lex.cc: MY_LEX_NUMBER_IDENT, MY_LEX_INT_OR_REAL, MY_LEX_REAL), and
// false where the server reads the text from i as a name, or as no plain
// number.
func (l *lexer) numberEnd(i int) (int, bool) {
	s, n := l.s, len(l.s)
	digit := func(j int) bool { return j < n && s[j] >= '0' && s[j] <= '9' && !l.atDelim(j) }
	part := func(j int) bool { return j < n && isWordPart(s[j]) && !l.atDelim(j) }
	if s[i] == '0' && i+1 < n && (s[i+1] == 'x' || s[i+1] == 'b') && !l.atDelim(i+1) {
		// 0x1F, 0b101: the prefix in lower case only; directly followed
		// by any other character of a name, the whole is a name.
		hex := s[i+1] == 'x'
		j := i + 2
		for j < n && !l.atDelim(j) && ((hex && isHexDigit(s[j])) || (!hex && (s[j] == '0' || s[j] == '1'))) {
			j++
		}
		return j, !part(j)
	}
	j := i
	for digit(j) {
		j++
	}
	if part(j) {
		// 1e5, 1E+5 and 1e-5 are numbers; 1abc, 1e and 1e+x are names.
		if s[j] == 'e' || s[j] == 'E' {
			k := j + 1
			if k < n && (s[k] == '+' || s[k] == '-') {
				k++
			}
			if digit(k) {
				for digit(k) {
					k++
				}
				return k, true
			}
		}
		return j, false
	}
	if j < n && s[j] == '.' && !l.atDelim(j) && !(j+1 < n && s[j+1] == '.') {
		// 1.5, 1., 1.5e3; 1..2 is the integer 1 and two points.
		k := j + 1
		for digit(k) {
			k++
		}
		if k < n && (s[k] == 'e' || s[k] == 'E') && !l.atDelim(k) {
			m := k + 1
			if m < n && (s[m] == '+' || s[m] == '-') {
				m++
			}
			if !digit(m) {
				// MY_LEX_CHAR: an exponent without digits is no number.
				return k, false
			}
			for digit(m) {
				m++
			}
			return m, true
		}
		return k, true
	}
	return j, true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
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
	// quoted marks a string or a quoted name that touches what follows it.
	quoted := func(t token) token {
		if !t.open && l.touches(t.end, false) {
			t.touch = true
		}
		return t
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
		l.exec = true
		t = token{kind: tokMarker, start: start, end: j, versioned: maria || j > digits, opener: true}
	case c == '*' && l.exec && l.i+1 < n && s[l.i+1] == '/':
		l.exec = false
		t = token{kind: tokMarker, start: start, end: l.i + 2}
	case c == '\'':
		end, ok := str('\'', l.m.backslashes)
		t = quoted(token{kind: tokString, start: start, end: end, open: !ok})
	case c == '"' && l.m.ansiQuotes:
		end, ok := str('"', false)
		t = quoted(token{kind: tokQuoted, word: s[start:end], start: start, end: end, open: !ok})
	case c == '"':
		end, ok := str('"', l.m.backslashes)
		t = quoted(token{kind: tokString, start: start, end: end, open: !ok})
	case c == '`':
		end, ok := str('`', false)
		t = quoted(token{kind: tokQuoted, word: s[start:end], start: start, end: end, open: !ok})
	case c == '[' && l.m.brackets:
		// sql_lex.cc: under MSSQL, [ starts a name delimited by ].
		end, ok := str(']', false)
		t = quoted(token{kind: tokQuoted, word: s[start:end], start: start, end: end, open: !ok})
	case isWordStart(c):
		j := l.i + 1
		for j < n && isWordPart(s[j]) && !l.atDelim(j) {
			j++
		}
		t = token{kind: tokWord, word: strings.ToUpper(s[l.i:j]), start: start, end: j, unread: c == '$'}
		if j < n && l.isQuote(s[j]) && !l.atDelim(j) {
			t = l.prefixed(t)
		}
	case c >= '0' && c <= '9':
		j := l.i + 1
		for j < n && (isWordPart(s[j]) || s[j] == '.') && !l.atDelim(j) {
			j++
		}
		t = token{kind: tokOther, word: "0", start: start, end: j}
		if l.i >= l.name {
			// Outside the name after "@": the number as the server reads
			// it, and what touches it.
			end, number := l.numberEnd(l.i)
			if !number || l.touches(end, true) {
				t.touch = true
				end = max(end, j)
			}
			t.end = end
		}
	default:
		t = token{kind: tokOther, word: string(c), start: start, end: l.i + 1, unread: !isPunctuation(c)}
		if c == '@' && l.i+1 < n && !l.isQuote(s[l.i+1]) && s[l.i+1] != '@' {
			// The server reads the name after "@" (a user variable, or
			// the host of an account), or after "@@", as one name of
			// letters, digits, ".", "_", "$" and bytes from 0x80 up.
			j := l.i + 1
			for j < n && (isWordPart(s[j]) || s[j] == '.') && !l.atDelim(j) {
				j++
			}
			l.name = j
		}
	}
	l.i = t.end
	return t, true
}

// prefixed reads a word directly followed by a quote (touching): N'...' and
// _charset'...' stay a word and a string; X'...' and B'...' become one token
// when only hexadecimal or binary digits stand between the quotes, as the
// server reads them; anything else touches.
func (l *lexer) prefixed(t token) token {
	s, n := l.s, len(l.s)
	if s[t.end] != '\'' {
		t.touch = true
		return t
	}
	switch {
	case t.word == "N", strings.HasPrefix(t.word, "_"):
		return t
	case t.word == "X", t.word == "B":
		j := t.end + 1
		for j < n && ((t.word == "X" && isHexDigit(s[j])) || (t.word == "B" && (s[j] == '0' || s[j] == '1'))) {
			j++
		}
		if j < n && s[j] == '\'' {
			end := j + 1
			return token{kind: tokString, start: t.start, end: end, touch: l.touches(end, false)}
		}
	}
	t.touch = true
	return t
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

// maxDelimiter is the longest DELIMITER the console takes, in bytes. A longer
// one is refused with the whole script: looking for a long delimiter at every
// byte of a word would make splitting cost the product of the two lengths (the
// second review's L2: 2.5 seconds for a delimiter of 333K characters), and no
// script needs more than a few characters.
const maxDelimiter = 16

// split cuts a script into statements. A script whose DELIMITER is longer than
// maxDelimiter gives no statements; Split refuses it (splitScript).
func split(script string, m mode) []engine.Statement {
	st, _ := splitScript(script, m)
	return st
}

// splitScript cuts a script into statements, or refuses it.
func splitScript(script string, m mode) ([]engine.Statement, error) {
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
			l.exec = false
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
				if len(fields[0]) > maxDelimiter {
					return nil, rejected("nothing was run: the script sets a DELIMITER of %d characters; "+
						"the console takes one of at most %d", len(fields[0]), maxDelimiter)
				}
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
				if l.delim == "" && parens == 0 && !l.exec && b.depth(current) == 0 {
					flush()
					b = blocks{}
					continue
				}
			}
		}
		current = append(current, t)
	}
	flush()
	return out, nil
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
	open  int // blocks open after the tokens read so far
	read  int // tokens read so far
	first int // the first token that is not an executed comment's marker, as far as read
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
	var commas map[int]bool
	var stack []int
	for i := b.read; i < len(tokens); i++ {
		switch other(i) {
		case "(":
			stack = append(stack, i)
		case ",":
			if len(stack) > 0 {
				if commas == nil {
					commas = make(map[int]bool)
				}
				commas[stack[len(stack)-1]] = true
			}
		case ")":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	// The leading markers are passed over once, not at every call: the
	// second review's M2 (75 000 executed comments before a block of 600 000
	// semicolons) took 1 minute 37 seconds when they were counted again at
	// every semicolon.
	if b.first == b.read {
		for b.first < len(tokens) && tokens[b.first].kind == tokMarker {
			b.first++
		}
	}
	first := b.first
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

func isWord(t token, w string) bool  { return t.kind == tokWord && t.word == w }
func isOther(t token, w string) bool { return t.kind == tokOther && t.word == w }
