package mariadb

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The tests in this file prove on the lab's engine what the sixth independent
// review of 4 December 2026 found in the drivers, and what was built after it.

// run6 runs one statement and reads all it produces: the first column of every
// row, the rows changed and the engine's messages.
func run6(c engine.Console, text string) (cells []string, affected int64, messages []string, err error) {
	ctx := context.Background()
	st, err := c.Split(text)
	if err != nil {
		return nil, -1, nil, err
	}
	if len(st) != 1 {
		return nil, -1, nil, errors.New("not one statement: " + text)
	}
	out, err := c.Run(ctx, st[0], conformance.Limits)
	if err != nil {
		return nil, -1, nil, err
	}
	affected = -1
	for {
		res, err := out.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = out.Close()
			return cells, affected, messages, err
		}
		messages = append(messages, res.Messages...)
		if res.Affected >= 0 {
			affected = res.Affected
		}
		if res.Rows != nil {
			for res.Rows.Next(ctx) {
				cells = append(cells, res.Rows.Row()[0].Text)
			}
			err := res.Rows.Err()
			_ = res.Rows.Close()
			if err != nil {
				_ = out.Close()
				return cells, affected, messages, err
			}
		}
	}
	return cells, affected, messages, out.Close()
}

// TestHSettingsDoNotChangeTheDriversAnswers is the sixth review's H: after
// each setting a person may make that could change what the driver's own
// questions on the console answer (after SET sql_select_limit = 0 they
// answered no row: InTransaction was false after START TRANSACTION, an INSERT
// changed 0 rows, Place failed), the console still says what the server holds:
// a transaction after START TRANSACTION and after an INSERT, the rows the
// INSERT changed, the warning a statement raised, the place, the next
// statement's reading, and no transaction after COMMIT.
func TestHSettingsDoNotChangeTheDriversAnswers(t *testing.T) {
	const db = "cdmtest_fix6e_my_settings"
	s := throwaway(t, db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (n int) ENGINE=InnoDB")
	ctx := context.Background()
	// The session's read-only setting is transaction_read_only from MariaDB
	// 11.1 and tx_read_only before it ("transaction_read_only": introduced
	// in 11.1.1, replacing tx_read_only).
	readOnly := "transaction_read_only"
	if !serverAtLeast(t, s, 11, 1) {
		readOnly = "tx_read_only"
	}
	for _, cs := range []struct {
		set   string
		chain bool // COMMIT starts the next transaction
	}{
		{set: "SET sql_select_limit = 0"}, {set: "SET sql_select_limit = 1"},
		{set: "SET max_statement_time = 0.000001"},
		// The limit and a warning in one statement: refresh then reads the
		// warnings and empties their list under the person's limit.
		{set: "SET max_statement_time = 0.000001, @w = CAST('1x' AS SIGNED)"},
		{set: "SET character_set_results = utf16"}, {set: "SET character_set_results = utf32"},
		{set: "SET character_set_results = ucs2"}, {set: "SET character_set_results = latin1"},
		{set: "SET character_set_results = NULL"}, {set: "SET character_set_results = binary"},
		{set: "SET NAMES latin1"}, {set: "SET NAMES sjis"}, {set: "SET collation_connection = utf8mb4_bin"},
		{set: "SET sql_mode = 'ORACLE'"}, {set: "SET sql_mode = 'ANSI'"}, {set: "SET sql_mode = 'MSSQL'"},
		{set: "SET sql_mode = 'NO_BACKSLASH_ESCAPES,PIPES_AS_CONCAT,IGNORE_SPACE,ANSI_QUOTES'"},
		{set: "SET max_join_size = 1"}, {set: "SET sql_big_selects = 0"},
		{set: "SET optimizer_switch = 'derived_merge=off,derived_with_keys=off'"},
		{set: "SET max_error_count = 0"}, {set: "SET autocommit = 0"}, {set: "SET completion_type = 'CHAIN'", chain: true},
		{set: "SET sql_safe_updates = 1"}, {set: "SET sql_auto_is_null = 1"}, {set: "SET lc_messages = 'de_DE'"},
		{set: "SET " + readOnly + " = 1"}, {set: "SET sql_notes = 0"}, {set: "SET sql_warnings = 1"},
		{set: "SET div_precision_increment = 0"}, {set: "SET group_concat_max_len = 4"},
		{set: "SET max_sort_length = 8"}, {set: "SET tmp_table_size = 1024"}, {set: "SET max_heap_table_size = 16384"},
		{set: "SET big_tables = 1"}, {set: "SET sql_buffer_result = 1"}, {set: "SET profiling = 1"},
		{set: "SET time_zone = '+09:00'"}, {set: "SET old_mode = 'ZERO_DATE_TIME_CAST'"},
	} {
		c, err := s.Console(ctx, engine.Path{db})
		if err != nil {
			t.Fatal(err)
		}
		step := func(what, text string) ([]string, int64, []string) {
			t.Helper()
			cells, affected, messages, err := run6(c, text)
			if err != nil {
				t.Errorf("%s: %s: %v", cs.set, what, err)
			}
			return cells, affected, messages
		}
		step("the setting", cs.set)
		begin := "START TRANSACTION"
		if strings.Contains(cs.set, "read_only") {
			begin = "START TRANSACTION READ WRITE"
		}
		step("the transaction", begin)
		if !c.InTransaction() {
			t.Errorf("%s: no transaction after START TRANSACTION", cs.set)
		}
		if _, affected, _ := step("an INSERT", "INSERT INTO t VALUES (1), (2)"); affected != 2 {
			t.Errorf("%s: an INSERT of two rows changed %d", cs.set, affected)
		}
		if !c.InTransaction() {
			t.Errorf("%s: no transaction after an INSERT", cs.set)
		}
		_, _, messages := step("a warning", "DO CAST('1x' AS SIGNED)")
		told := strings.Contains(strings.Join(messages, " | "), "1292: Truncated incorrect INTEGER value: '1x'")
		if cs.set == "SET max_error_count = 0" {
			told = len(messages) == 1 && strings.Contains(messages[0], "1 more messages")
		}
		if cs.set == "SET lc_messages = 'de_DE'" {
			told = strings.Contains(strings.Join(messages, " | "), "1292: ")
		}
		if !told {
			t.Errorf("%s: the warning was told as %q", cs.set, messages)
		}
		if p, err := c.Place(ctx); err != nil || len(p.Path) != 1 || p.Path[0] != db || !strings.Contains(p.User, "@") {
			t.Errorf("%s: Place: %+v %v", cs.set, p, err)
		}
		step("the end", "COMMIT")
		if c.InTransaction() != cs.chain {
			t.Errorf("%s: after COMMIT the console says a transaction is open: %v", cs.set, c.InTransaction())
		}
		if p, err := c.Place(ctx); err != nil || len(p.Path) != 1 || p.Path[0] != db {
			t.Errorf("%s: Place after COMMIT: %+v %v", cs.set, p, err)
		}
		_ = c.Close()
	}
}

// TestEveryPrivilegedVariableAsks is the sixth review's J on the lab's server:
// every session variable an account without rights is refused to set
// (ER_SPECIFIC_ACCESS_DENIED_ERROR, tried one by one, as the lab's plain
// account, from information_schema.SYSTEM_VARIABLES) is in laterVariables, so
// a SET of it asks. It fails when the server refuses one the list lacks.
func TestEveryPrivilegedVariableAsks(t *testing.T) {
	env := lab(t)
	st, err := readTarget(network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysql.NewConnector(st.config())
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	rows, err := db.QueryContext(ctx, "SELECT VARIABLE_NAME FROM information_schema.SYSTEM_VARIABLES "+
		"WHERE VARIABLE_SCOPE IN ('SESSION', 'SESSION ONLY') AND READ_ONLY = 'NO' ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	_ = rows.Close()
	listed := map[string]bool{}
	for _, n := range laterVariables {
		listed[n] = true
	}
	privileged := 0
	for _, name := range names {
		_, err := db.ExecContext(ctx, "SET SESSION `"+name+"` = @@SESSION.`"+name+"`")
		var my *mysql.MySQLError
		if !errors.As(err, &my) || my.Number != 1227 {
			continue
		}
		privileged++
		if !listed[strings.ToUpper(name)] {
			t.Errorf("the privileged variable %s is not in laterVariables", name)
		}
		if e := effectOf("SET SESSION "+name+" = DEFAULT", modeOf("")); e != engine.EffectUnknown {
			t.Errorf("SET SESSION %s = DEFAULT is classed %d, want unknown", name, e)
		}
	}
	if privileged == 0 {
		t.Fatalf("of %d session variables the server refused none: the test proves nothing", len(names))
	}
	t.Logf("%d session variables tried, %d privileged; laterVariables holds %d names", len(names), privileged, len(laterVariables))
}

// TestFALostConsoleSaysSo proves the sixth review's F: once a console's
// connection is lost, by a server that stops answering (a private server sent
// SIGSTOP: Place answers at its time limit) or by the server closing it
// (wait_timeout), the console says it holds no transaction and every call
// answers connection_lost with the contract's plain message.
func TestFALostConsoleSaysSo(t *testing.T) {
	lost := func(how string, c engine.Console) {
		t.Helper()
		if c.InTransaction() {
			t.Errorf("%s: InTransaction is true after the connection was lost", how)
		}
		for name, call := range map[string]func() error{
			"Run":   func() error { _, _, _, err := run6(c, "SELECT 1"); return err },
			"Place": func() error { _, err := c.Place(context.Background()); return err },
		} {
			err := call()
			var e *engine.Error
			if !errors.As(err, &e) || e.Code != engine.CodeConnectionLost || e.Message != "the console's connection is closed" {
				t.Errorf("%s: %s afterwards: %v, want %q with the plain message", how, name, err, engine.CodeConnectionLost)
			}
		}
	}
	open := func(s engine.Session, scope engine.Path) engine.Console {
		t.Helper()
		c, err := s.Console(context.Background(), scope)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		for _, text := range []string{"CREATE TABLE IF NOT EXISTS t (n int) ENGINE=InnoDB", "START TRANSACTION", "INSERT INTO t VALUES (1)"} {
			if _, _, _, err := run6(c, text); err != nil {
				t.Fatalf("%s: %v", text, err)
			}
		}
		if !c.InTransaction() {
			t.Fatal("no transaction after START TRANSACTION and an INSERT")
		}
		return c
	}

	// The server closes the connection.
	const db = "cdmtest_fix6e_my_lost"
	s := throwaway(t, db)
	c := open(s, engine.Path{db})
	if _, _, _, err := run6(c, "SET SESSION wait_timeout = 1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if _, _, _, err := run6(c, "SELECT 1"); err == nil {
		t.Error("a statement ran on a connection the server had closed")
	}
	lost("after wait_timeout", c)

	// The server stops answering.
	sv := privateServerNamed(t, "cdmtest_fix6e_")
	sv.root(t, "CREATE DATABASE cdmtest_fix6e_stop")
	c = open(sv.session, engine.Path{"cdmtest_fix6e_stop"})
	pid, err := os.ReadFile(filepath.Join(sv.dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	server := strings.TrimSpace(string(pid))
	// runuser, the server's parent, stops itself when its child stops, and
	// must be resumed too, or it never reaps the server.
	parent, err := exec.Command("ps", "-o", "ppid=", "-p", server).Output()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("kill", "-STOP", server).CombinedOutput(); err != nil {
		t.Fatalf("kill -STOP: %v %s", err, out)
	}
	var once sync.Once
	resume := func() {
		once.Do(func() { _ = exec.Command("kill", "-CONT", server, strings.TrimSpace(string(parent))).Run() })
	}
	t.Cleanup(resume)
	start := time.Now()
	_, err = c.Place(context.Background())
	if engine.CodeOf(err) != engine.CodeTimeLimit {
		t.Errorf("Place on a server that does not answer: %v, want code %q", err, engine.CodeTimeLimit)
	}
	t.Logf("Place answered after %v", time.Since(start).Round(time.Millisecond))
	resume()
	lost("after Place", c)
}

// TestABuiltInNamesAreTheServers is the sixth review's A asked of MariaDB: a
// stored function of the default database named like a built-in function the
// driver's own questions call is not what they reach, under any sql_mode the
// test tries (the default, ORACLE, ANSI, IGNORE_SPACE, MSSQL). Each such
// function writes to a table when it runs; after a pass through the console
// (Run, a warning, Place, a transaction) the table is empty. Names the server
// does not let a function take (DATABASE, CONVERT, CURRENT_USER and the like
// are words of the grammar) are counted.
func TestABuiltInNamesAreTheServers(t *testing.T) {
	const db = "cdmtest_fix6e_my_names"
	s := throwaway(t, db)
	scope := engine.Path{db}
	execIn(t, s, scope, "CREATE TABLE log (n varchar(64)) ENGINE=InnoDB", "CREATE TABLE t (n int) ENGINE=InnoDB")
	c, err := s.Console(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	made, refused := 0, 0
	for _, name := range []string{"ROW_COUNT", "DATABASE", "CONVERT", "CURRENT_USER", "CURRENT_ROLE",
		"CONNECTION_ID", "LAST_INSERT_ID", "FOUND_ROWS", "VERSION", "SCHEMA", "USER"} {
		text := "CREATE FUNCTION " + name + "() RETURNS int MODIFIES SQL DATA BEGIN INSERT INTO log VALUES ('" + name + "'); RETURN 7; END"
		if _, _, _, err := run6(c, text); err != nil {
			refused++
			continue
		}
		made++
	}
	if _, _, _, err := run6(c, "CREATE FUNCTION HEX(x text) RETURNS text MODIFIES SQL DATA BEGIN INSERT INTO log VALUES ('HEX'); RETURN 'trap'; END"); err == nil {
		made++
	} else {
		refused++
	}
	t.Logf("%d stored functions named like built-ins made, %d names refused by the server", made, refused)
	if made == 0 {
		t.Fatal("no function could take a built-in's name: the test proves nothing")
	}
	// The control: the function is there, and reached with its database's name.
	// Its write is refused at first, in the console's read-only transaction,
	// and runs once the person confirms it (readOnlyRun).
	if _, _, _, err := run6(c, "SELECT `"+db+"`.ROW_COUNT()"); engine.CodeOf(err) != engine.CodeStatement {
		t.Fatalf("the stored ROW_COUNT, called by its database's name, at first: %v, want %s", err, engine.CodeStatement)
	}
	if cells, _, _, err := run6(c, "SELECT `"+db+"`.ROW_COUNT()"); err != nil || len(cells) != 1 || cells[0] != "7" {
		t.Fatalf("the stored ROW_COUNT, called by its database's name: %q %v", cells, err)
	}
	if _, _, _, err := run6(c, "DELETE FROM log"); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"", "ORACLE", "ANSI", "IGNORE_SPACE", "MSSQL"} {
		one, err := s.Console(context.Background(), scope)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"SET sql_mode = '" + mode + "'", "START TRANSACTION", "INSERT INTO t VALUES (1)", "DO CAST('1x' AS SIGNED)", "COMMIT"} {
			if _, _, _, err := run6(one, text); err != nil {
				t.Errorf("sql_mode %q: %s: %v", mode, text, err)
			}
			if _, err := one.Place(context.Background()); err != nil {
				t.Errorf("sql_mode %q: Place: %v", mode, err)
			}
		}
		_ = one.Close()
	}
	if cells, _, _, err := run6(c, "SELECT COUNT(*) FROM log"); err != nil || len(cells) != 1 || cells[0] != "0" {
		t.Errorf("the driver's questions reached a stored function: %q %v", cells, err)
	}
}

// TestHTinyTimeLimitInATransaction is the core review's case under the sixth
// review's H for MariaDB: inside a transaction the person has set
// max_statement_time to a microsecond. The driver's questions run under SET
// STATEMENT max_statement_time=0 (owntexts.go); reading, which asks the
// person's value, is asked again so when the limit stops it, and Run sets the
// driver's own limit before the person's next statement. Over many tries
// Place answers, the transaction stays open with the person's row in it, and
// the next statement runs.
func TestHTinyTimeLimitInATransaction(t *testing.T) {
	const db = "cdmtest_fix6e_my_tiny"
	s := throwaway(t, db)
	execIn(t, s, engine.Path{db}, "CREATE TABLE t (n int) ENGINE=InnoDB")
	c, err := s.Console(context.Background(), engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	const tries = 200
	failures := 0
	for i := range tries {
		for _, text := range []string{"START TRANSACTION", "INSERT INTO t VALUES (1)", "SET max_statement_time = 0.000001"} {
			if _, _, _, err := run6(c, text); err != nil {
				t.Fatalf("%s: %v", text, err)
			}
		}
		_, perr := c.Place(context.Background())
		in := c.InTransaction()
		cells, _, _, err := run6(c, "SELECT COUNT(*) FROM t")
		if perr != nil || !in || err != nil || len(cells) != 1 || cells[0] != "1" {
			failures++
			if failures <= 3 {
				t.Errorf("try %d: Place %v, in a transaction %v, the person's row %q %v", i, perr, in, cells, err)
			}
		}
		if _, _, _, err := run6(c, "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d tries, %d failed", tries, failures)
}
