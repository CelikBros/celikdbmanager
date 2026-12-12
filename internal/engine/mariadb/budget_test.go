package mariadb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// The lab's accounts of the budget fixture, made by the server's administrator
// as the panel makes a customer's account, and removed by the test that made
// them, also when it fails.
const (
	budgetUser  = "cdmtest_budget"
	budgetWatch = "cdmtest_budget_watch"
	budgetDB    = "cdmtest_budget"
	budgetOther = "cdmtest_budget_other"
	budgetRole  = "cdmtest_budget_role"
	budgetIn    = "cdmtest_budget_in"
)

func newPassword(t *testing.T) string {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "Cdm" + hex.EncodeToString(b)
}

// rawConn opens a connection with the library alone, outside the driver.
func rawConn(env map[string]string, user, pw string) (*sql.DB, error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net = user, pw, "tcp"
	cfg.Addr = net.JoinHostPort(env["MARIADB_HOST"], env["MARIADB_PORT"])
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	return db, nil
}

// budgetFixture makes the fixture of a sign-in's options on the lab's server.
//
// Limited is an account WITH MAX_USER_CONNECTIONS 1 ("CREATE USER", MariaDB:
// "Resource Limit Options", the most simultaneous connections of the
// account), with every right on two databases of its own and nothing else.
// The privileged accounts hold one right each beyond that. Inside is an
// account like Limited with rights on the first database alone, written as the
// panel writes them ("_" escaped, grantPattern), for the sign-ins bound to a
// list of it, which refuse Limited (grantsChecked).
func budgetFixture(env map[string]string, tls string) func(t *testing.T) conformance.BudgetFixture {
	return func(t *testing.T) conformance.BudgetFixture {
		ctx := context.Background()
		type priv struct {
			user, grant string
			details     []string
		}
		privs := []priv{
			{"cdmtest_priv_global", "GRANT PROCESS ON *.* TO %s", []string{rightGlobal}},
			// The grant option, given globally, has the server list every
			// database to the account, its own among them (grantsQuery,
			// "shown"): both ways.
			{"cdmtest_priv_option", "GRANT USAGE ON *.* TO %s WITH GRANT OPTION", []string{rightGlobal, rightSystem}},
			{"cdmtest_priv_mysql", "GRANT SELECT ON mysql.* TO %s", []string{rightSystem}},
			{"cdmtest_priv_pattern", "GRANT SELECT ON `%`.* TO %s", []string{rightSystem}},
			{"cdmtest_priv_table", "GRANT SELECT ON mysql.db TO %s", []string{rightSystem}},
			{"cdmtest_priv_column", "GRANT SELECT (Host) ON mysql.db TO %s", []string{rightSystem}},
			{"cdmtest_priv_sys", "GRANT SELECT ON sys.* TO %s", []string{rightSystem}},
			// A database pattern that matches sys only ("_" matches one
			// character): it reaches no accounts' table, so nothing but
			// the pattern's match says it.
			{"cdmtest_priv_like", "GRANT SELECT ON `s_s`.* TO %s", []string{rightSystem}},
			// A routine of a server's own database, which only SHOW GRANTS
			// shows.
			{"cdmtest_priv_routine", "GRANT EXECUTE ON FUNCTION sys.format_bytes TO %s", []string{rightSystem}},
			{"cdmtest_priv_role", "GRANT " + budgetRole + " TO %s", []string{rightRole}},
			{"cdmtest_priv_proxy", "GRANT PROXY ON '" + budgetUser + "'@'%' TO %s", []string{rightProxy}},
			// SELECT on every database reads the server's own as well.
			{"cdmtest_priv_two", "GRANT RELOAD, SELECT ON *.* TO %s", []string{rightGlobal, rightSystem}},
		}
		account := func(user string) string { return "'" + user + "'@'%'" }
		drop := func() {
			statements := []string{"DROP DATABASE IF EXISTS " + budgetDB, "DROP DATABASE IF EXISTS " + budgetOther,
				"DROP USER IF EXISTS " + account(budgetUser) + ", " + account(budgetWatch) + ", " + account(budgetIn)}
			for _, p := range privs {
				statements = append(statements, "DROP USER IF EXISTS "+account(p.user))
			}
			asRoot(t, env, append(statements, "DROP ROLE IF EXISTS "+budgetRole)...)
		}
		drop()
		t.Cleanup(drop)

		limitedPassword, watchPassword, inPassword := newPassword(t), newPassword(t), newPassword(t)
		asRoot(t, env,
			"CREATE DATABASE "+budgetDB, "CREATE DATABASE "+budgetOther,
			"CREATE TABLE "+budgetDB+".budget_rows (n int PRIMARY KEY, label varchar(20) NOT NULL) ENGINE=InnoDB",
			"INSERT INTO "+budgetDB+".budget_rows SELECT seq, CONCAT('row-', seq) FROM "+budgetDB+".seq_1_to_250",
			"CREATE USER "+account(budgetUser)+" IDENTIFIED BY '"+limitedPassword+"' WITH MAX_USER_CONNECTIONS 1",
			"CREATE TABLE "+budgetOther+".budget_rows (n int PRIMARY KEY, label varchar(20) NOT NULL) ENGINE=InnoDB",
			"GRANT ALL ON `cdmtest\\_budget`.* TO "+account(budgetUser),
			"GRANT ALL ON `cdmtest\\_budget\\_other`.* TO "+account(budgetUser),
			"CREATE USER "+account(budgetIn)+" IDENTIFIED BY '"+inPassword+"' WITH MAX_USER_CONNECTIONS 1",
			"GRANT ALL ON `cdmtest\\_budget`.* TO "+account(budgetIn),
			// The watcher counts the account's sessions: seeing other
			// accounts' threads takes PROCESS ("SHOW PROCESSLIST").
			"CREATE USER "+account(budgetWatch)+" IDENTIFIED BY '"+watchPassword+"'",
			"GRANT PROCESS ON *.* TO "+account(budgetWatch),
			"CREATE ROLE "+budgetRole)

		login := func(user, pw string) conformance.Login {
			return conformance.Login{Target: network(env, user, tls), Secrets: password(pw)}
		}
		f := conformance.BudgetFixture{
			Limited: login(budgetUser, limitedPassword),
			Scope:   engine.Path{budgetDB},
			Other:   engine.Path{budgetOther},
			Sleep:   func(seconds int) string { return "SELECT SLEEP(" + strconv.Itoa(seconds) + ")" },
			Begin:   "BEGIN", Rollback: "ROLLBACK",
			ReadOther: "SELECT n FROM " + budgetOther + ".budget_rows",
			Inside:    login(budgetIn, inPassword),
		}
		for _, p := range privs {
			pw := newPassword(t)
			asRoot(t, env, "CREATE USER "+account(p.user)+" IDENTIFIED BY '"+pw+"'",
				strings.ReplaceAll(p.grant, "%s", account(p.user)))
			f.Privileged = append(f.Privileged, conformance.PrivilegedLogin{Name: p.user, Login: login(p.user, pw), Details: p.details})
		}

		watcher, err := rawConn(env, budgetWatch, watchPassword)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = watcher.Close() })
		f.Sessions = func() int {
			var n int
			if err := watcher.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = ?", budgetUser).Scan(&n); err != nil {
				return 99
			}
			return n
		}
		f.InsideSessions = func() int {
			var n int
			if err := watcher.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = ?", budgetIn).Scan(&n); err != nil {
				return 99
			}
			return n
		}
		f.Spend = func(t *testing.T) func() {
			db, err := rawConn(env, budgetUser, limitedPassword)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.PingContext(ctx); err != nil {
				_ = db.Close()
				t.Fatalf("another program's connection: %v", err)
			}
			return func() { _ = db.Close() }
		}
		f.Lift = func(t *testing.T) func() {
			asRoot(t, env, "ALTER USER "+account(budgetUser)+" WITH MAX_USER_CONNECTIONS 2")
			return func() { asRoot(t, env, "ALTER USER "+account(budgetUser)+" WITH MAX_USER_CONNECTIONS 1") }
		}
		deadline := time.Now().Add(5 * time.Second)
		for f.Sessions() != 0 && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		return f
	}
}

// The refusals of a connection at a limit, by their numbers and the server's
// own messages ("MariaDB Error Code Reference"): the server's limit and the
// global per-user limit always, an account's resource limit only when it
// limits connections.
func TestARefusedConnectionAtALimitIsTold(t *testing.T) {
	for _, c := range []struct {
		number  uint16
		message string
		limited bool
	}{
		{1040, "Too many connections", true},
		{1203, "User cdmtest_budget already has more than 'max_user_connections' active connections", true},
		{1226, "User 'cdmtest_budget' has exceeded the 'max_user_connections' resource (current value: 1)", true},
		{1226, "User 'cdmtest_budget' has exceeded the 'max_connections_per_hour' resource (current value: 10)", true},
		{1226, "User 'cdmtest_budget' has exceeded the 'max_queries_per_hour' resource (current value: 10)", false},
		{1226, "User 'cdmtest_budget' has exceeded the 'max_updates_per_hour' resource (current value: 10)", false},
		{1045, "Access denied for user 'cdmtest_budget'@'localhost' (using password: YES)", false},
	} {
		if got := connectionLimited(c.number, c.message); got != c.limited {
			t.Fatalf("%d %q: %v", c.number, c.message, got)
		}
	}
}

// An account whose grants are on database patterns that match none of the
// server's own databases is let in under the refusal of privileged users: a
// pattern counts only when it matches mysql, performance_schema or sys.
func TestAPatternThatMatchesNoServerDatabaseIsLetIn(t *testing.T) {
	env := lab(t)
	const user = "cdmtest_pattern_ok"
	account := "'" + user + "'@'%'"
	drop := func() { asRoot(t, env, "DROP USER IF EXISTS "+account) }
	drop()
	t.Cleanup(drop)
	pw := newPassword(t)
	asRoot(t, env, "CREATE USER "+account+" IDENTIFIED BY '"+pw+"'",
		"GRANT ALL ON `cdmtest"+`\_pattern\_`+"%`.* TO "+account,
		"GRANT SELECT ON `my_ql_`.* TO "+account,
		"GRANT SELECT ON `sy`.* TO "+account)
	s, err := Driver{}.OpenWith(context.Background(), network(env, user, tlsEncrypt), password(pw), engine.OpenOptions{RefusePrivileged: true})
	if err != nil {
		t.Fatalf("an account of patterns that match no server database: %v", err)
	}
	_ = s.Close()
}

// The library's own pool bound (as many connections as the budget) is a wait
// of its own: work that finds every connection of the pool held otherwise
// than by a place waits at most the budget's wait and a dial's time, and is
// answered as busy, never kept for ever.
func TestAConnectionHeldOutsideTheBudgetIsWaitedForBoundedly(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	const wait = 2 * time.Second
	opened, err := Driver{}.OpenWith(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]),
		engine.OpenOptions{Connections: 1, Wait: wait})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	s := opened.(*session)
	held, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	listed := make(chan error, 1)
	start := time.Now()
	go func() { _, err := s.List(ctx, nil, ""); listed <- err }()
	select {
	case err := <-listed:
		var ee *engine.Error
		if !errors.As(err, &ee) || ee.Code != engine.CodeConnectionBusy {
			t.Fatalf("want connection_busy, got %v", err)
		}
		if took := time.Since(start); took < wait || took > wait+pinBeyond+5*time.Second {
			t.Fatalf("answered after %v", took)
		}
	case <-time.After(wait + pinBeyond + 15*time.Second):
		t.Fatal("the wait for the pool's connection has no bound")
	}
	_ = held.Close()
	if _, err := s.List(ctx, nil, ""); err != nil {
		t.Fatalf("once the connection was given back: %v", err)
	}
}
