package conformance

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// everyone proves on the harness's engine that a refusal of a privileged user
// counts the rights given to every user as the user's own
// (BudgetFixture.Everyone), with Inside where the fixture gives it (a driver
// that refuses Limited bound to a list of Scope's database) and Limited
// otherwise.
func everyone(t *testing.T, h Harness, f BudgetFixture) {
	if len(f.Everyone) == 0 {
		t.Log("the fixture gives no right to every user on this server (the engine has none, " +
			"or the driver's own tests give them on a server of their own)")
		return
	}
	l := f.Limited
	if f.Inside.Target.Driver != "" {
		l = f.Inside
	}
	EveryoneCounts(t, h.Driver, l, f.Scope, f.Everyone)
}

// EveryoneCounts proves that a refusal of a privileged user counts the rights
// given to every user as the user's own: for each of grants, l, bound to
// scope's database under the options of a sign-in of the panel way (one
// connection, the refusal of a privileged user), is refused naming the ways
// or let in, and once the right is taken back it is let in again. The time
// each sign-in took is logged beside that of the sign-in before any right was
// given, so that what the check adds to a sign-in is seen. A driver whose
// engine gives such a right to every account of the server runs it on a
// server of its own test's making, so that no right is given to every account
// of a shared server.
func EveryoneCounts(t *testing.T, d engine.Driver, l Login, scope engine.Path, grants []EveryoneGrant) {
	t.Helper()
	ctx := context.Background()
	o := engine.OpenOptions{Connections: 1, Wait: budgetWait, RefusePrivileged: true, MaxRow: engine.MaxRowLimit * 16,
		Databases: []string{scope[0]}}
	signIn := func() (time.Duration, error) {
		start := time.Now()
		deadline := start.Add(10 * time.Second)
		for {
			s, err := engine.OpenWith(ctx, d, l.Target, l.Secrets, o)
			if engine.CodeOf(err) == engine.CodeConnectionLimit && time.Now().Before(deadline) {
				// The engine still counts the previous sign-in's connection.
				time.Sleep(100 * time.Millisecond)
				start = time.Now()
				continue
			}
			took := time.Since(start)
			if s != nil {
				_ = s.Close()
			}
			return took, err
		}
	}
	took, err := signIn()
	if err != nil {
		t.Fatalf("before any right is given to every user: %v", err)
	}
	t.Logf("a sign-in with no right given to every user took %v", took)
	for _, g := range grants {
		revoke := g.Grant(t)
		took, err := signIn()
		revoke()
		if len(g.Details) == 0 {
			if err != nil {
				t.Errorf("%s: the sign-in is refused: %v", g.Name, err)
			}
		} else {
			ee := wantCode(t, g.Name, err, engine.CodePrivileged)
			got, want := slices.Clone(ee.Details), slices.Clone(g.Details)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%s: refused for %v, want %v", g.Name, ee.Details, g.Details)
			}
		}
		t.Logf("%s: the sign-in took %v", g.Name, took)
		if _, err := signIn(); err != nil {
			t.Errorf("%s taken back: the sign-in is refused: %v", g.Name, err)
		}
	}
}
