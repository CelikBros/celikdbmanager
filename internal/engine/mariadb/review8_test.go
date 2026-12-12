package mariadb

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove what the eighth independent review of 4
// December 2026 found in the drivers, and what was built after it.

// standIn is a server that speaks the start of the client/server protocol
// ("Client/Server Protocol", "Connection": the initial handshake packet,
// protocol 10, and the authentication switch request) and asks the client
// for its password in clear text (the mysql_clear_password plugin, "Authentication
// Plugin - mysql_clear_password"), as a server standing in for the real one
// would. It returns its address and what the client sent, once the client
// has gone.
func standIn(t *testing.T) (string, func() []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan []byte, 1)
	go func() {
		defer l.Close()
		c, err := l.Accept()
		if err != nil {
			got <- nil
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		packet := func(seq byte, payload []byte) {
			head := []byte{byte(len(payload)), byte(len(payload) >> 8), byte(len(payload) >> 16), seq}
			_, _ = c.Write(append(head, payload...))
		}
		var hello bytes.Buffer
		hello.WriteByte(10)
		hello.WriteString("5.7.0-standin\x00")
		_ = binary.Write(&hello, binary.LittleEndian, uint32(7))
		hello.WriteString("abcdefgh\x00")
		// CLIENT_LONG_PASSWORD, LONG_FLAG, CONNECT_WITH_DB, PROTOCOL_41,
		// TRANSACTIONS, SECURE_CONNECTION; PLUGIN_AUTH above.
		_ = binary.Write(&hello, binary.LittleEndian, uint16(0xA20D))
		hello.WriteByte(45)
		_ = binary.Write(&hello, binary.LittleEndian, uint16(2))
		_ = binary.Write(&hello, binary.LittleEndian, uint16(0x0008))
		hello.WriteByte(21)
		hello.Write(make([]byte, 10))
		hello.WriteString("ijklmnopqrst\x00")
		hello.WriteString("mysql_native_password\x00")
		packet(0, hello.Bytes())
		var all bytes.Buffer
		buf := make([]byte, 4096)
		n, _ := c.Read(buf)
		all.Write(buf[:n])
		// The authentication switch request: 0xFE, the plugin, its data.
		packet(2, append([]byte("\xfemysql_clear_password\x00"), 0))
		_, _ = io.Copy(&all, c)
		got <- all.Bytes()
	}()
	return l.Addr().String(), func() []byte {
		select {
		case b := <-got:
			return b
		case <-time.After(15 * time.Second):
			t.Fatal("the stand-in server never finished")
			return nil
		}
	}
}

// TestACleartextPasswordIsNeverSent is the eighth review's L3 on this
// driver: the library refuses the mysql_clear_password plugin unless
// AllowCleartextPasswords is set ("go-sql-driver/mysql": allowCleartextPasswords,
// "false" by default), and the driver sets it false (config). A stand-in
// server that asks for the password in clear text gets nothing, over every
// connection kind; with the setting on, the same stand-in reads it, so the
// test proves something.
func TestACleartextPasswordIsNeverSent(t *testing.T) {
	const secret = "cdmtest-fix8e-the-password"
	addr, sent := standIn(t)
	host, port, _ := net.SplitHostPort(addr)
	target := engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: host, fieldPort: port, fieldTLS: tlsOff, fieldUser: "u",
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := New().Open(ctx, target, password(secret))
	if s != nil {
		_ = s.Close()
	}
	if err == nil {
		t.Fatal("a sign-in to the stand-in server came back")
	}
	if b := sent(); bytes.Contains(b, []byte(secret)) {
		t.Fatalf("the password went to the stand-in server in clear text: %q", b)
	}
	// The refusal is the driver's own words, under CodeTLS, never the
	// library's, which point at a connection string this tool has none of.
	if engine.CodeOf(err) != engine.CodeTLS || err.Error() != errCleartext.Error() ||
		strings.Contains(err.Error(), "allowCleartextPasswords") {
		t.Errorf("refused with %s: %v; want errCleartext", engine.CodeOf(err), err)
	}
	// The library's error that the driver maps, pinned to its words
	// (errors.go of go-sql-driver/mysql v1.11.0), so that a new version
	// that changes them is seen.
	if !strings.Contains(mysql.ErrCleartextPassword.Error(), "allowCleartextPasswords=1") {
		t.Errorf("the library's refusal reads %q", mysql.ErrCleartextPassword)
	}

	addr, sent = standIn(t)
	host, port, _ = net.SplitHostPort(addr)
	target.Values[fieldHost], target.Values[fieldPort] = host, port
	st, err := readTarget(target, password(secret))
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.config()
	cfg.AllowCleartextPasswords = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	_ = db.PingContext(ctx)
	_ = db.Close()
	if b := sent(); !bytes.Contains(b, []byte(secret)) {
		t.Fatalf("with cleartext passwords allowed the stand-in server read nothing: the test proves nothing (%q)", b)
	}
}

// TestOrReplaceResetsWhoseRightsADefinitionRunsWith proves the eighth review's
// H2 on a private server: an account allowed to create in a database, which
// is refused a table, reads it through a view, a procedure or a function its
// owner made with SQL SECURITY INVOKER once that account has run CREATE OR
// REPLACE of it without the clause: the definition is dropped and made again
// with the account as its definer and SQL SECURITY DEFINER, while the
// reader's grant on it stays. A trigger made again takes the account as its
// definer. ALTER VIEW by its definer keeps the old SQL SECURITY (as the
// reviewer reasoned). Each OR REPLACE asks.
func TestOrReplaceResetsWhoseRightsADefinitionRunsWith(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_fix8e_")
	const db = "cdmtest_fix8e_s"
	const owner, other, reader = "cdmtest_fix8e_owner", "cdmtest_fix8e_other", "cdmtest_fix8e_reader"
	const ownerPw, otherPw, readerPw = "cdmtest-fix8e-owner-1", "cdmtest-fix8e-other-1", "cdmtest-fix8e-reader-1"
	sv.root(t, "CREATE DATABASE "+db,
		"CREATE TABLE "+db+".secret (v TEXT)", "INSERT INTO "+db+".secret VALUES ('hidden')",
		"CREATE TABLE "+db+".t (id INT PRIMARY KEY)",
		"CREATE USER "+owner+"@localhost IDENTIFIED BY '"+ownerPw+"'",
		"CREATE USER "+other+"@localhost IDENTIFIED BY '"+otherPw+"'",
		"CREATE USER "+reader+"@localhost IDENTIFIED BY '"+readerPw+"'",
		"GRANT ALL PRIVILEGES ON "+db+".* TO "+owner+"@localhost WITH GRANT OPTION",
		"GRANT ALL PRIVILEGES ON "+db+".* TO "+other+"@localhost")
	if out, err := sv.as(owner, ownerPw,
		"CREATE SQL SECURITY INVOKER VIEW "+db+".v AS SELECT v FROM "+db+".secret",
		"GRANT SELECT ON "+db+".v TO "+reader+"@localhost",
		"CREATE PROCEDURE "+db+".p() SQL SECURITY INVOKER SELECT v FROM "+db+".secret",
		"GRANT EXECUTE ON PROCEDURE "+db+".p TO "+reader+"@localhost",
		"CREATE FUNCTION "+db+".f() RETURNS TEXT SQL SECURITY INVOKER READS SQL DATA RETURN (SELECT v FROM "+db+".secret LIMIT 1)",
		"GRANT EXECUTE ON FUNCTION "+db+".f TO "+reader+"@localhost",
		"CREATE TABLE "+db+".log (who TEXT)",
		"CREATE TRIGGER "+db+".g BEFORE INSERT ON "+db+".t FOR EACH ROW INSERT INTO "+db+".log VALUES (CURRENT_USER())"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, d := range []struct{ read, replace string }{
		{"SELECT v FROM " + db + ".v", "CREATE OR REPLACE VIEW v AS SELECT v FROM secret"},
		{"CALL " + db + ".p()", "CREATE OR REPLACE PROCEDURE p() SELECT v FROM secret"},
		{"SELECT " + db + ".f()", "CREATE OR REPLACE FUNCTION f() RETURNS TEXT READS SQL DATA RETURN (SELECT v FROM secret LIMIT 1)"},
	} {
		if out, err := sv.as(reader, readerPw, d.read); err == nil {
			t.Fatalf("with the caller's rights the reader read %q by %q: the test proves nothing", out, d.read)
		}
		if e := effectOf(d.replace, modeOf("")); e != engine.EffectUnknown {
			t.Errorf("%q is classed %d, want unknown (asks)", d.replace, e)
		}
		if out, err := sv.as(other, otherPw, "USE "+db+"; "+d.replace); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if out, err := sv.as(reader, readerPw, d.read); err != nil || out != "hidden" {
			t.Errorf("after %q the reader got %q %v, want hidden", d.replace, out, err)
		} else {
			t.Logf("after %q by another account the reader read %q by %q", d.replace, out, d.read)
		}
	}
	const trigger = "CREATE OR REPLACE TRIGGER g BEFORE INSERT ON t FOR EACH ROW INSERT INTO log VALUES (CURRENT_USER())"
	if e := effectOf(trigger, modeOf("")); e != engine.EffectUnknown {
		t.Errorf("%q is classed %d, want unknown (asks)", trigger, e)
	}
	if out, err := sv.as(other, otherPw, "USE "+db+"; "+trigger); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := sv.root(t, "SELECT DEFINER FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = '"+db+"' AND TRIGGER_NAME = 'g'"); got != other+"@localhost" {
		t.Errorf("the replaced trigger's definer is %q", got)
	}

	// ALTER VIEW by the view's definer keeps SQL SECURITY INVOKER.
	if out, err := sv.as(owner, ownerPw, "CREATE OR REPLACE SQL SECURITY INVOKER VIEW "+db+".v AS SELECT v FROM "+db+".secret",
		"ALTER VIEW "+db+".v AS SELECT v FROM "+db+".secret"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := sv.root(t, "SELECT SECURITY_TYPE FROM information_schema.VIEWS WHERE TABLE_SCHEMA = '"+db+"' AND TABLE_NAME = 'v'"); got != "INVOKER" {
		t.Errorf("after ALTER VIEW the view runs with %q", got)
	}
	if e := effectOf("ALTER VIEW v AS SELECT v FROM secret", modeOf("")); e != engine.EffectStructure {
		t.Errorf("ALTER VIEW is classed %d, want a change of structure", e)
	}
}

// TestTheSortNamesTheTablesColumn proves the eighth review's L1, found on
// PostgreSQL, closed on this engine too: a column named as a select expression
// of the driver's read (NULL and OCTET_LENGTH(`b`) beside a binary column b)
// or as a function the read calls is sorted by its own values, page by page.
func TestTheSortNamesTheTablesColumn(t *testing.T) {
	sv := privateServerWith(t, "cdmtest_fix8e_")
	const db = "cdmtest_fix8e_sort"
	ctx := context.Background()
	execIn(t, sv.session, nil, "CREATE DATABASE "+db)
	c := openIn(t, sv.session, db)
	names := []string{"NULL", "OCTET_LENGTH(`b`)", "OCTET_LENGTH(CAST(`id` AS CHAR))", "LEFT", "OCTET_LENGTH", "CAST", "CHAR"}
	for i, name := range names {
		table := "s" + strconv.Itoa(i)
		conformance.Exec(t, c, "CREATE TABLE "+table+" (id INT PRIMARY KEY, "+quote(name)+" INT, b BLOB)",
			"INSERT INTO "+table+" SELECT seq, 13 - seq, REPEAT('x', (seq * 7) % 12) FROM seq_1_to_12")
		ref := engine.Ref{Path: engine.Path{db}, Kind: engine.KindTable, Name: table}
		for _, desc := range []bool{false, true} {
			var got []string
			for offset := int64(0); offset < 12; offset += 5 {
				rows, err := sv.session.Read(ctx, engine.ReadRequest{Relation: ref, Sort: []engine.Order{{Column: name, Descending: desc}},
					Offset: offset, Limits: engine.Limits{Timeout: conformance.Limits.Timeout, MaxRows: 5, MaxCellBytes: 100}})
				if err != nil {
					t.Errorf("%s: %v", name, err)
					break
				}
				for rows.Next(ctx) {
					got = append(got, rows.Row()[1].Text)
				}
				_ = rows.Close()
			}
			want := "1,2,3,4,5,6,7,8,9,10,11,12"
			if desc {
				want = "12,11,10,9,8,7,6,5,4,3,2,1"
			}
			if strings.Join(got, ",") != want {
				t.Errorf("the column %q sorted (descending %v) reads %s", name, desc, strings.Join(got, ","))
			}
		}
	}
}
