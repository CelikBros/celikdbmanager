package mariadb

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// errNoPasswordCheck answers a sign-in the server let through without
// checking the person's password (passwordChecked). The connection is closed
// already.
var errNoPasswordCheck = &engine.Error{Code: engine.CodeNoPasswordCheck, Position: -1, Message: "the server let the sign-in " +
	"through without checking the password: the account is identified by the system account of the program that " +
	"connects (unix_socket), has no password, is the anonymous account, or the server runs without its accounts " +
	"(skip-grant-tables). This tool signs in only where the server checks the password: the account for this user and " +
	"address must be identified by a password (mysql_native_password or ed25519), without unix_socket. Nothing was run " +
	"on that connection but the question of how it was signed in"}

// errNoPassword answers a sign-in without a password, before any connection
// is made (Driver.Open): an account without a password signs in with the
// empty one, and nothing the server says afterwards tells that apart from a
// checked password.
var errNoPassword = &engine.Error{Code: engine.CodeNoPasswordCheck, Position: -1, Message: "no password was given. This " +
	"tool signs in only with a password the server checks: the account for this user and address must be identified by " +
	"a password"}

// passwordChecked refuses a connection whose sign-in did not rest on the
// password the person gave. A session has a password (Driver.Open refuses
// an empty one before connecting). Nothing of the driver's has run on the
// connection yet: the
// library sends no statement on connecting (config: no Params, no SET NAMES),
// and this check runs before charsets.
//
// The packets of the sign-in do not tell. The server's first packet names its
// default method, and the library answers with the password scrambled for it;
// an account identified via unix_socket then signs in without asking for
// anything more, as an account of mysql_native_password does: the plugin needs
// no client part ("Authentication Plugin - Unix Socket", MariaDB: the server
// asks the operating system which user owns the other end of the socket). So
// the server is asked, in one SELECT that reads two values and nothing else:
//   - @@external_user is not NULL: a plugin that takes the user from outside
//     the server signed the connection in ("external_user": "External user
//     name set by the plugin used to authenticate the client. NULL if native
//     MariaDB authentication is used"; MySQL: "With native (built-in) MySQL
//     authentication, or if the plugin does not set the value, this
//     variable is NULL"). On the lab's MariaDB 11.8 it is the system user's
//     name after unix_socket, also for an account identified via
//     "unix_socket OR mysql_native_password" signed in with its right
//     password over the socket (the first method that succeeds wins), and
//     NULL after mysql_native_password and ed25519
//     (TestASignInWithoutAPasswordIsRefused). PAM and GSSAPI may set it too
//     (not run): the library cannot sign in with either, as it has no client
//     part for PAM's dialog nor for GSSAPI (auth_*.go, go-sql-driver/mysql
//     v1.11.0) and cleartext passwords are refused (config). The methods it
//     can sign in with are mysql_native_password, client_ed25519 and parsec
//     (MariaDB) and caching_sha2_password and sha256_password (MySQL), all of
//     which check a password;
//   - CURRENT_USER() names no user: the anonymous account (the empty user name at a host), which
//     a sign-in reaches when no account of the given name matches, or a server
//     started with skip-grant-tables, under which every sign-in is let
//     through and CURRENT_USER() is "@" (lab, 11.8; "CURRENT_USER");
//     MySQL names that user "skip-grants user" ("skip-grant-tables", MySQL;
//     not run: the lab has no MySQL).
//
// Where @@external_user does not tell (a connection over the Unix socket to a
// server before MariaDB 11.6, or one whose version is not known to set it,
// externalUserTells), a second question asks how the account is identified
// (identifiedByPasswords), and a check that cannot tell refuses. network is
// the connection's ("unix" or "tcp") and version the one the server's first
// packet named ("" when not read).
func passwordChecked(ctx context.Context, conn driver.Conn, network, version string) error {
	q, ok := conn.(driver.QueryerContext)
	if !ok {
		return &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "how the connection was signed in could not be asked"}
	}
	values, err := oneRow(ctx, q, "SELECT @@external_user, CURRENT_USER()", 2)
	if err != nil {
		return err
	}
	if values[0] != nil {
		return errNoPasswordCheck
	}
	current, ok := text(values[1])
	if !ok {
		return errNoPasswordCheck
	}
	user := current
	if i := strings.LastIndexByte(current, '@'); i >= 0 {
		user = current[:i]
	}
	if user == "" || user == "skip-grants user" {
		return errNoPasswordCheck
	}
	if network != "unix" || externalUserTells(version) {
		return nil
	}
	return identifiedByPasswords(ctx, q)
}

// externalUserTells reports whether @@external_user names the system user
// after a unix_socket sign-in on the server whose first packet named version:
// on MariaDB from 11.6. "Authentication Plugin - Unix Socket" (MariaDB): "From
// MariaDB 11.6: ... the external_user system variable contains the OS user";
// before 11.6 "the plugin only checks whether the OS socket user id matches the
// MariaDB user name" and does not set it (the plugin's source in the 10.11
// series has no external_user; on the lab's 10.11.14 it is NULL after root's
// unix_socket sign-in, and on 11.8 it is the system user's name, also for an
// account identified via unix_socket without AS, as Debian's root is,
// TestASignInWithoutAPasswordIsRefused). MariaDB 10.x sent its version after
// the prefix "5.5.5-" ("Initial Handshake Packet", MariaDB), which is skipped.
//
// Any other answer (a version that is not MariaDB's, as MySQL's, which does
// not name MariaDB in it, or none read) does not tell: MySQL's auth_socket
// plugin was not run (the lab has no MySQL), and the account is asked about.
func externalUserTells(version string) bool {
	if !strings.Contains(version, "MariaDB") {
		return false
	}
	version = strings.TrimPrefix(version, "5.5.5-")
	major, rest, ok := strings.Cut(version, ".")
	if !ok {
		return false
	}
	minor, _, _ := strings.Cut(rest, ".")
	ma, err1 := strconv.Atoi(major)
	mi, err2 := strconv.Atoi(minor)
	if err1 != nil || err2 != nil {
		return false
	}
	return ma > 11 || ma == 11 && mi >= 6
}

// passwordMethods are the methods that check a password the client sends:
// mysql_native_password, ed25519 and parsec (MariaDB), caching_sha2_password
// and sha256_password (MySQL). They are the methods the library signs in
// with (passwordChecked).
var passwordMethods = map[string]bool{
	"mysql_native_password": true, "ed25519": true, "parsec": true,
	"caching_sha2_password": true, "sha256_password": true,
}

// identifiedByPasswords asks the server how the account the connection signed
// in as is identified, where @@external_user does not tell: a connection over
// the Unix socket to a server where unix_socket does not set it. The plugin
// signs in only over the socket ("when connecting to MariaDB via the local
// Unix socket file", "Authentication Plugin - Unix Socket", MariaDB; its source
// returns an error for any connection that is not a socket's, and on the lab's
// 10.11 an account identified via unix_socket alone cannot sign in over TCP),
// so a connection over TCP is not asked.
//
// "SHOW CREATE USER" (MariaDB): "The statement requires the SELECT privilege
// for the mysql database, except for the current user"; MySQL says the same of
// its own. CURRENT_USER names the account the server matched the sign-in to,
// not the name given (proven on the lab's 10.11 for an account without any
// privilege). The connection passes only if the answer names one or more
// methods and each of them is a password's (passwordMethods); a method that is
// not (unix_socket, or any other), an answer that cannot be read, or a refusal
// refuses the connection, as a check that cannot tell must.
func identifiedByPasswords(ctx context.Context, q driver.QueryerContext) error {
	values, err := oneRow(ctx, q, "SHOW CREATE USER CURRENT_USER", 1)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return errNoPasswordCheck
	}
	statement, ok := text(values[0])
	if !ok {
		return errNoPasswordCheck
	}
	methods, ok := identifiedMethods(statement)
	if !ok || len(methods) == 0 {
		return errNoPasswordCheck
	}
	for _, m := range methods {
		if !passwordMethods[strings.ToLower(m)] {
			return errNoPasswordCheck
		}
	}
	return nil
}

// identifiedMethods reads the methods an account is identified with from the
// statement SHOW CREATE USER answers, and reports whether it could read them.
// The forms are the IDENTIFIED clause of CREATE USER ("CREATE USER", MariaDB
// and MySQL):
//
//	IDENTIFIED BY PASSWORD 'hash'                        mysql_native_password
//	IDENTIFIED {VIA | WITH} method [{USING | AS | BY} 'string']
//	    [OR method [{USING | AS | BY} 'string']] ...
//
// A method is a word or a quoted name (MySQL quotes it). A statement without
// the clause names no method; one whose clause does not follow these forms is
// not read. Quoted text (the account's name, its host, a hash) is skipped as a
// whole, so a word inside it is never taken for a keyword.
func identifiedMethods(statement string) ([]string, bool) {
	toks, ok := accountTokens(statement)
	if !ok {
		return nil, false
	}
	i := 0
	for i < len(toks) && !toks[i].is("IDENTIFIED") {
		i++
	}
	if i == len(toks) {
		return nil, true
	}
	i++
	at := func(k int) accountToken {
		if k < len(toks) {
			return toks[k]
		}
		return accountToken{}
	}
	switch {
	case at(i).is("BY") && at(i+1).is("PASSWORD") && at(i+2).quoted == '\'':
		return []string{"mysql_native_password"}, true
	case at(i).is("VIA"), at(i).is("WITH"):
	default:
		return nil, false
	}
	i++
	var methods []string
	for {
		m := at(i)
		// A method is a word or a quoted name, a single quote included
		// (MySQL's form, 'caching_sha2_password'); an empty one, or any
		// other token, is not read.
		if m.text == "" || m.quoted == 0 && !m.word {
			return nil, false
		}
		methods = append(methods, m.text)
		i++
		if at(i).is("USING") || at(i).is("AS") || at(i).is("BY") {
			if at(i+1).quoted != '\'' {
				return nil, false
			}
			i += 2
		}
		if !at(i).is("OR") {
			return methods, true
		}
		i++
	}
}

// accountToken is a word, a quoted text or one other character of the
// statement SHOW CREATE USER answers.
type accountToken struct {
	text   string
	word   bool
	quoted byte // the quote, 0 when not quoted
}

func (t accountToken) is(keyword string) bool {
	return t.word && strings.EqualFold(t.text, keyword)
}

// accountTokens splits the statement into tokens. Quoted text ends at its
// quote; a doubled quote and a backslash before any character stay inside it
// (MariaDB writes a quote in a string doubled or escaped, "String Literals").
// A quote that is not closed makes the statement unreadable.
func accountTokens(s string) ([]accountToken, bool) {
	var toks []accountToken
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '\'' || c == '"' || c == '`':
			var b strings.Builder
			j := i + 1
			closed := false
			for j < len(s) {
				if s[j] == '\\' && c != '`' && j+1 < len(s) {
					b.WriteByte(s[j+1])
					j += 2
					continue
				}
				if s[j] == c {
					if j+1 < len(s) && s[j+1] == c {
						b.WriteByte(c)
						j += 2
						continue
					}
					closed = true
					j++
					break
				}
				b.WriteByte(s[j])
				j++
			}
			if !closed {
				return nil, false
			}
			toks = append(toks, accountToken{text: b.String(), quoted: c})
			i = j
		case c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80:
			j := i
			for j < len(s) && (s[j] == '_' || s[j] == '$' || s[j] >= '0' && s[j] <= '9' || s[j] >= 'a' && s[j] <= 'z' ||
				s[j] >= 'A' && s[j] <= 'Z' || s[j] >= 0x80) {
				j++
			}
			toks = append(toks, accountToken{text: s[i:j], word: true})
			i = j
		default:
			toks = append(toks, accountToken{text: s[i : i+1]})
			i++
		}
	}
	return toks, true
}

// oneRow runs a statement and reads its first row of n values.
func oneRow(ctx context.Context, q driver.QueryerContext, statement string, n int) ([]driver.Value, error) {
	rows, err := q.QueryContext(ctx, statement, nil)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if len(rows.Columns()) != n {
		return nil, &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "the server did not say how the connection was signed in"}
	}
	values := make([]driver.Value, n)
	if err := rows.Next(values); err != nil {
		if errors.Is(err, io.EOF) {
			err = &engine.Error{Code: engine.CodeEngine, Position: -1, Message: "the server did not say how the connection was signed in"}
		}
		return nil, err
	}
	return values, nil
}

// text is a value the server sent as text.
func text(v driver.Value) (string, bool) {
	switch v := v.(type) {
	case []byte:
		return string(v), true
	case string:
		return v, true
	}
	return "", false
}
