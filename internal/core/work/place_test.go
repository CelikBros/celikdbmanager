package work

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// placeConsole opens a console on c1 in place and returns it with the stub's
// own console.
func placeConsole(t *testing.T, place engine.Path) (*Console, *coretest.Console, coretest.Driver) {
	t.Helper()
	w, d, _ := workspace(t)
	cid, err := w.NewConsole(context.Background(), "c1", place)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	return k, k.ec.(*coretest.Console), d
}

// ask runs script on k with confirmation and returns the confirmation it asks
// for; it fails the test when the script ran instead.
func ask(t *testing.T, k *Console, script, confirmation string) *ConfirmationRequired {
	t.Helper()
	_, err := k.Run(context.Background(), script, confirmation, limits)
	var asked *ConfirmationRequired
	if !errors.As(err, &asked) {
		t.Fatalf("%q was not asked about: %v", script, err)
	}
	return asked
}

func dropped(ec *coretest.Console) bool {
	return slices.ContainsFunc(ec.Ran(), func(s string) bool { return s == "drop t" })
}

// A confirmation names the place the server says, not the one the console
// was opened in, and the place is asked only on the confirmation path.
func TestAConfirmationNamesThePlaceTheServerSays(t *testing.T) {
	k, _, d := placeConsole(t, engine.Path{"a"})
	if _, err := k.Run(context.Background(), "move path b s; move search s x; move user u; select 1", "", limits); err != nil {
		t.Fatal(err)
	}
	if n := d.PlaceCalls(); n != 0 {
		t.Fatalf("the place was asked %d times for a script that asks nothing", n)
	}
	_, _ = k.Status()
	asked := ask(t, k, "drop t", "")
	want := engine.Place{Path: engine.Path{"b", "s"}, Search: []string{"s", "x"}, User: "u"}
	if !asked.Where.Known || !slices.Equal(asked.Where.Place.Path, want.Path) ||
		!slices.Equal(asked.Where.Place.Search, want.Search) || asked.Where.Place.User != want.User {
		t.Fatalf("the place: %+v", asked.Where)
	}
	if !slices.Equal(asked.OpenedPath, engine.Path{"a"}) {
		t.Fatalf("the opened path: %v", asked.OpenedPath)
	}
	if n := d.PlaceCalls(); n != 1 {
		t.Fatalf("the place was asked %d times for one confirmation", n)
	}
}

// When the console does not say where, the confirmation says why, as one of
// two markers, and nothing of the error.
func TestAPlaceNotKnownIsSaidAsSuch(t *testing.T) {
	for _, c := range []struct {
		mode coretest.PlaceMode
		want string
	}{{coretest.PlaceNotNow, PlaceNotNow}, {coretest.PlaceFails, PlaceError}} {
		k, _, d := placeConsole(t, engine.Path{"a"})
		d.SetPlace(c.mode)
		asked := ask(t, k, "drop t", "")
		if asked.Where.Known || asked.Where.Unknown != c.want || asked.Where.Place.User != "" {
			t.Fatalf("mode %d: %+v", c.mode, asked.Where)
		}
	}
}

// A confirmation runs only where it was given. Between the confirmation and
// the confirmed run the place moves (by no run of this console: as another
// session's doing may move it), or becomes known or unknown: nothing runs,
// and the answer is a new confirmation with the place as it is now. Only an
// exact match runs, and an unknown place matches only the same marker.
func TestAConfirmationRunsOnlyWhereItWasGiven(t *testing.T) {
	start := engine.Place{Path: engine.Path{"a"}, Search: []string{"s"}, User: "app"}
	moved := func(f func(p *engine.Place)) func(*coretest.Console, coretest.Driver) {
		return func(ec *coretest.Console, d coretest.Driver) {
			p := engine.Place{Path: slices.Clone(start.Path), Search: slices.Clone(start.Search), User: start.User}
			f(&p)
			ec.Move(p)
		}
	}
	mode := func(m coretest.PlaceMode) func(*coretest.Console, coretest.Driver) {
		return func(_ *coretest.Console, d coretest.Driver) { d.SetPlace(m) }
	}
	for _, c := range []struct {
		name         string
		before, then func(*coretest.Console, coretest.Driver)
		runs         bool
	}{
		{"nothing moved", nil, nil, true},
		{"the path moved", nil, moved(func(p *engine.Place) { p.Path = engine.Path{"b"} }), false},
		{"the path grew", nil, moved(func(p *engine.Place) { p.Path = engine.Path{"a", "s"} }), false},
		{"the search list moved", nil, moved(func(p *engine.Place) { p.Search = []string{"t", "s"} }), false},
		{"the user moved", nil, moved(func(p *engine.Place) { p.User = "admin" }), false},
		{"known became not now", nil, mode(coretest.PlaceNotNow), false},
		{"known became an error", nil, mode(coretest.PlaceFails), false},
		{"not now became known", mode(coretest.PlaceNotNow), mode(coretest.PlaceKnown), false},
		{"an error became known", mode(coretest.PlaceFails), mode(coretest.PlaceKnown), false},
		{"not now became an error", mode(coretest.PlaceNotNow), mode(coretest.PlaceFails), false},
		{"an error became not now", mode(coretest.PlaceFails), mode(coretest.PlaceNotNow), false},
		{"not now both times", mode(coretest.PlaceNotNow), nil, true},
		{"an error both times", mode(coretest.PlaceFails), nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			k, ec, d := placeConsole(t, engine.Path{"a"})
			ec.Move(start)
			if c.before != nil {
				c.before(ec, d)
			}
			first := ask(t, k, "drop t", "")
			if c.then != nil {
				c.then(ec, d)
			}
			_, err := k.Run(context.Background(), "drop t", first.Token, limits)
			if c.runs {
				if err != nil || !dropped(ec) {
					t.Fatalf("the confirmed script did not run: %v", err)
				}
				return
			}
			var again *ConfirmationRequired
			if !errors.As(err, &again) || dropped(ec) {
				t.Fatalf("the confirmed script ran after its place changed: %v", err)
			}
			if again.Token == first.Token {
				t.Fatal("the new confirmation has the old token")
			}
			if again.Where.Known == first.Where.Known && again.Where.Unknown == first.Where.Unknown &&
				slices.Equal(again.Where.Place.Path, first.Where.Place.Path) &&
				slices.Equal(again.Where.Place.Search, first.Where.Place.Search) && again.Where.Place.User == first.Where.Place.User {
				t.Fatalf("the new confirmation names the old place: %+v", again.Where)
			}
			// Confirmed where it now is, it runs.
			if _, err := k.Run(context.Background(), "drop t", again.Token, limits); err != nil || !dropped(ec) {
				t.Fatalf("confirmed again: %v", err)
			}
		})
	}
}

// The token signs the place so that no two places sign alike, whatever the
// names hold.
func TestATokenTellsEveryPlaceApart(t *testing.T) {
	w, _, _ := workspace(t)
	k := &Console{id: "k", connID: "c1", w: w}
	known := func(path, search []string, user string) Where {
		return Where{Known: true, Place: engine.Place{Path: path, Search: search, User: user}}
	}
	places := []Where{
		{Unknown: PlaceNotNow},
		{Unknown: PlaceError},
		known(nil, nil, ""),
		known([]string{"ab"}, nil, ""),
		known([]string{"a", "b"}, nil, ""),
		known([]string{"ab", ""}, nil, ""),
		known([]string{"a"}, []string{"b"}, ""),
		known(nil, []string{"a", "b"}, ""),
		known([]string{"a"}, nil, "b"),
		known([]string{"a\x00"}, nil, ""),
		known([]string{"a"}, []string{""}, ""),
		known(nil, nil, "not_now"),
	}
	seen := map[string]int{}
	for i, p := range places {
		tok := k.token("drop t", 0, p)
		if j, ok := seen[tok]; ok {
			t.Fatalf("places %d and %d sign alike: %+v, %+v", j, i, places[j], p)
		}
		seen[tok] = i
	}
	// An empty list and none are one place, as the contract counts them.
	if k.token("drop t", 0, known(nil, nil, "u")) != k.token("drop t", 0, known([]string{}, []string{}, "u")) {
		t.Fatal("an empty list and none sign differently")
	}
}

// Reading the place, comparing it and running are one step of the console:
// while the confirmed run waits for its place, another run of the same
// console is refused as busy, and cannot move the place in between.
func TestNoRunComesBetweenThePlaceAndTheRun(t *testing.T) {
	k, ec, d := placeConsole(t, engine.Path{"a"})
	first := ask(t, k, "drop t", "")
	release := d.HoldPlace()
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := k.Run(context.Background(), "drop t", first.Token, limits)
		done <- err
	}()
	waitFor(t, "the place to be asked", func() bool { return d.HeldPlaces() == 1 })
	second := make(chan error, 1)
	go func() {
		_, err := k.Run(context.Background(), "move path b", "", limits)
		second <- err
	}()
	select {
	case err := <-second:
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("a run while the place was read: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a second run waited instead of being refused as busy")
	}
	release()
	if err := <-done; err != nil || !dropped(ec) {
		t.Fatalf("the confirmed run: %v", err)
	}
}

// What the place repeats in the confirmation counts against the run's budget,
// as the target does: a place too large for what the statements left is
// refused, not answered past the budget.
func TestThePlaceCountsAgainstTheRunsBudget(t *testing.T) {
	reg, _ := registry(t)
	src := func(id string) (engine.Target, engine.Secrets, any, error) {
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, "about " + id, nil
	}
	w := New(Options{Registry: reg, Source: src, AboutCost: func(any) int { return RunBudget / 2 }})
	t.Cleanup(func() { _ = w.Close() })
	cid, err := w.NewConsole(context.Background(), "c1", nil)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	ec := k.ec.(*coretest.Console)
	// Each "<" is written as six bytes: about 0.6 of the budget.
	ec.Move(engine.Place{Search: []string{strings.Repeat("<", RunBudget/10)}})
	if _, err := k.Run(context.Background(), "drop t", "", limits); !errors.Is(err, ErrScriptTooLarge) {
		t.Fatalf("a place that does not fit: %v", err)
	}
	// A small place fits.
	ec.Move(engine.Place{Path: engine.Path{"a"}})
	ask(t, k, "drop t", "")
}

// A Place under way is asked with the run's context: Stop, the end of the
// sign-in (the workspace's) and the end of the request each interrupt it at
// once. Nothing runs, and nothing is asked of the person: the run answers
// "stopped".
func TestAPlaceUnderWayIsInterrupted(t *testing.T) {
	for _, c := range []struct {
		name  string
		end   func(w *Workspace, k *Console, cancel context.CancelFunc)
		ended bool
	}{
		{"by Stop", func(_ *Workspace, k *Console, _ context.CancelFunc) { k.Stop() }, false},
		{"by the sign-in's end", func(w *Workspace, _ *Console, _ context.CancelFunc) { _ = w.Close() }, true},
		{"by the request's end", func(_ *Workspace, _ *Console, cancel context.CancelFunc) { cancel() }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, d, _ := workspace(t)
			cid, err := w.NewConsole(context.Background(), "c1", engine.Path{"a"})
			if err != nil {
				t.Fatal(err)
			}
			k, _ := w.Console("c1", cid)
			ec := k.ec.(*coretest.Console)
			release := d.HoldPlace()
			defer release()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := k.Run(ctx, "drop t", "", limits)
				done <- err
			}()
			waitFor(t, "the place to be asked", func() bool { return d.HeldPlaces() == 1 })
			c.end(w, k, cancel)
			select {
			case err := <-done:
				var asked *ConfirmationRequired
				if errors.As(err, &asked) || engine.CodeOf(err) != engine.CodeStopped {
					t.Fatalf("the run after its Place was interrupted: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the Place under way was not interrupted")
			}
			if dropped(ec) {
				t.Fatal("the script ran")
			}
		})
	}
}

// A Place that does not answer is bounded by the core's own time (the
// workspace's place timeout, engine.PlaceTimeout in the program), whatever the
// driver does with its own bound: the run goes on, and the confirmation says
// the place is not known ("error").
func TestAPlaceIsBoundedByTheCoresOwnTime(t *testing.T) {
	reg, d := registry(t)
	src := func(id string) (engine.Target, engine.Secrets, any, error) {
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, "about " + id, nil
	}
	w := New(Options{Registry: reg, Source: src, PlaceTimeout: 200 * time.Millisecond})
	t.Cleanup(func() { _ = w.Close() })
	cid, err := w.NewConsole(context.Background(), "c1", nil)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	release := d.HoldPlace()
	defer release()
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := k.Run(context.Background(), "drop t", "", limits)
		done <- err
	}()
	select {
	case err := <-done:
		var asked *ConfirmationRequired
		if !errors.As(err, &asked) || asked.Where.Known || asked.Where.Unknown != PlaceError {
			t.Fatalf("after the place's time: %v", err)
		}
		if took := time.Since(start); took < 200*time.Millisecond {
			t.Fatalf("answered after %v, before the place's time", took)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a Place that does not answer held the run")
	}
	// The program's own bound is the contract's.
	w2 := New(Options{Registry: reg, Source: src})
	defer w2.Close()
	if w2.placeTimeout != engine.PlaceTimeout {
		t.Fatalf("the place's time is %v", w2.placeTimeout)
	}
}
