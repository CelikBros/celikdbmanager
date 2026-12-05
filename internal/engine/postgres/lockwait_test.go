package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// While another session holds ACCESS EXCLUSIVE on a table (LOCK TABLE, "Explicit
// Locking"), Describe answers within the lock limit, for the lab user and for
// a user without rights alike, both not superusers: with the code locked for a
// table that has a default, because pg_get_expr opens the relation and waits
// for its lock (readBegin's lock_timeout stops the wait); and with the
// description for a table without one, whose description reads the catalogues
// only, which take no lock on the relation (run on the lab's 17.12).
func TestADescribeUnderAccessExclusiveAnswersInTime(t *testing.T) {
	const db = "cdmtest_lockwait_pg"
	env := lab(t)
	s, c := throwaway(t, db)
	ctx := context.Background()
	must(t, c, "CREATE TABLE withdef (id int PRIMARY KEY, a int DEFAULT 1)")
	must(t, c, "CREATE TABLE nodef (id int PRIMARY KEY, a int)")
	plain, err := New().Open(ctx, network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	limit := engine.StructureLockWait + 3*time.Second
	for _, table := range []string{"withdef", "nodef"} {
		holder, err := s.Console(ctx, engine.Path{db})
		if err != nil {
			t.Fatal(err)
		}
		h := holder.(*console)
		must(t, h, "BEGIN")
		must(t, h, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
		for _, who := range []struct {
			name string
			s    engine.Session
		}{{"the lab user", s}, {"a user without rights", plain}} {
			start := time.Now()
			rel, err := who.s.Describe(ctx, engine.Ref{Path: engine.Path{db, "public"}, Kind: engine.KindTable, Name: table})
			took := time.Since(start)
			t.Logf("%s, %s: %v after %v", table, who.name, err, took.Round(time.Millisecond))
			switch {
			case took > limit:
				t.Errorf("%s, %s: took %v under the lock, past %v", table, who.name, took, limit)
			case table == "withdef" && engine.CodeOf(err) != engine.CodeLocked:
				t.Errorf("%s, %s: %v, want code %q", table, who.name, err, engine.CodeLocked)
			case table == "nodef" && (err != nil || len(rel.Columns) != 2):
				t.Errorf("%s, %s: %+v %v, want the description", table, who.name, rel, err)
			}
		}
		_ = holder.Close()
	}
}
