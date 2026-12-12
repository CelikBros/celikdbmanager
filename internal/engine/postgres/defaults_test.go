package postgres

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

const defaultsPort = 55477

// TestAStoredDefaultNotInUTF8KeepsTheConsoleShut proves defaultsReportable on
// a private cluster whose databases are SQL_ASCII, with the server's log of
// connections.
//
// From PostgreSQL 18 (the cluster runs the lab server's major version): for
// each way a default is stored for the session (the user in the database, the
// user, the database, every role), a setting that holds a byte that is not
// UTF-8 refuses a console in that database with not_supported, and no
// connection to it is made, as the log shows; once the setting is reset the
// console opens. The setting stored there is one the server never reports
// (cdmtest.v, a setting of no module): on 18 no search path that is not
// UTF-8 is ever stored or set, and none is sent. The defaults of the user and
// of every role apply in a UTF8 database of the same cluster as well, and
// defaultsQuery checks the bytes of a default as UTF-8 there too: a console
// in that database is refused with the same error, no connection to it is
// made, and once the setting is reset it opens. A default of the other
// database, or of the user in it, leaves a console there open.
//
// Before 18 nothing is refused, and the server answers: a console opens with
// each default, in the UTF8 database too, also with a stored search path that
// names a schema whose name is not UTF-8, and its place shows that schema
// with U+FFFD.
func TestAStoredDefaultNotInUTF8KeepsTheConsoleShut(t *testing.T) {
	if os.Getenv("CDM_LAB_PG_HOST") == "" && os.Getenv("CDM_LAB_REQUIRED") == "" {
		t.Skip("no lab engine: run lab/conformance.sh")
	}
	cl := startCluster(t, "cdmtest_dflt_", defaultsPort, "SQL_ASCII", "log_connections=on")
	s := cl.open(t)
	admin := openIn(t, s, nil)
	const db, utf = "cdmtest_dflt_a", "cdmtest_dflt_u"
	must(t, admin, "CREATE DATABASE "+db)
	must(t, admin, "CREATE DATABASE "+utf+" ENCODING 'UTF8' LC_COLLATE 'C' LC_CTYPE 'C' TEMPLATE template0")
	// The byte 0xff, made by the server: a literal would be checked as
	// UTF-8 when it is sent.
	const bad = "convert_from('\\xff41'::bytea, 'SQL_ASCII')"
	store := func(target, setting string) {
		t.Helper()
		must(t, admin, "DO $$ BEGIN EXECUTE format('ALTER "+target+" SET "+setting+" = %L', "+bad+"); END $$")
	}
	authorized := func(database string) int {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		b, err := os.ReadFile(filepath.Join(cl.dir, "log"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), "database="+database)
	}
	ctx := context.Background()
	open := func(database string) (engine.Console, error) {
		c, err := s.Console(ctx, engine.Path{database})
		if c != nil {
			t.Cleanup(func() { _ = c.Close() })
		}
		return c, err
	}
	if authorized("postgres") == 0 {
		t.Fatal("the cluster logs no connection with its database")
	}
	user := quote(cl.user)
	// shut checks a console in database with the default stored: from 18
	// refused with errDefaultNotUTF8 and no connection to the database made,
	// before 18 open.
	shut := func(way, database string) {
		t.Helper()
		before := authorized(database)
		c, err := open(database)
		if cl.major >= 18 {
			if engine.CodeOf(err) != engine.CodeNotSupported || err.Error() != errDefaultNotUTF8.Error() {
				t.Errorf("%s: a console in %s on %d: %v, want errDefaultNotUTF8", way, database, cl.major, err)
			}
			if after := authorized(database); after != before {
				t.Errorf("%s: the refusal made %d connections to %s", way, after-before, database)
			}
		} else if err != nil || c == nil {
			t.Errorf("%s: a console in %s on %d: %v, want it open", way, database, cl.major, err)
		}
	}
	for _, way := range []struct {
		name, target, reset string
		// everywhere: the default applies in every database, the UTF8 one
		// as well, where its bytes are checked as UTF-8 too (defaultsQuery).
		everywhere bool
	}{
		{"the user in the database", "ROLE " + user + " IN DATABASE " + db, "ALTER ROLE " + user + " IN DATABASE " + db + " RESET ALL", false},
		{"the user", "ROLE " + user, "ALTER ROLE " + user + " RESET ALL", true},
		{"the database", "DATABASE " + db, "ALTER DATABASE " + db + " RESET ALL", false},
		{"every role", "ROLE ALL", "ALTER ROLE ALL RESET ALL", true},
	} {
		store(way.target, "cdmtest.v")
		shut(way.name, db)
		if way.everywhere {
			shut(way.name, utf)
		} else if _, err := open(utf); err != nil {
			// A default of the other database does not reach this one.
			t.Errorf("%s: a console in the UTF8 database, where the default does not apply: %v", way.name, err)
		}
		must(t, admin, way.reset)
		if _, err := open(db); err != nil {
			t.Errorf("%s: after the reset the console: %v", way.name, err)
		}
		if _, err := open(utf); err != nil {
			t.Errorf("%s: after the reset a console in the UTF8 database: %v", way.name, err)
		}
	}
	if cl.major >= 18 {
		t.Logf("on %d every console was refused before connecting", cl.major)
		return
	}
	// Before 18 the stored search path itself, naming a schema whose name is
	// not UTF-8: the console opens, and its place shows the schema.
	in := openIn(t, s, engine.Path{db})
	must(t, in, "DO $$ BEGIN EXECUTE 'CREATE SCHEMA ' || quote_ident("+bad+"); END $$")
	must(t, admin, "DO $$ BEGIN EXECUTE format('ALTER DATABASE "+db+" SET search_path = %I', "+bad+"); END $$")
	c, err := open(db)
	if err != nil {
		t.Fatalf("a console with a stored search path not in UTF-8 on %d: %v", cl.major, err)
	}
	p := placeOf(t, c)
	if len(p.Path) != 2 || p.Path[1] != "�A" {
		t.Errorf("the place on %d: %+v", cl.major, p)
	}
	t.Logf("on %d the console opened with the stored search path, in %q", cl.major, p.Path)
}
