package work

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A confirmation says what it is for: each statement's place in the script,
// how many the script holds, and the console's about and path, which are the
// console's own copies.
func TestAConfirmationSaysWhatItIsFor(t *testing.T) {
	w, _, _ := workspace(t)
	place := engine.Path{"app", "public"}
	cid, err := w.NewConsole(context.Background(), "c1", place)
	if err != nil {
		t.Fatal(err)
	}
	place[0] = "changed"
	k, _ := w.Console("c1", cid)
	_, err = k.Run(context.Background(), "select 1; drop t; select 2; delete from t", "", limits)
	var asked *ConfirmationRequired
	if !errors.As(err, &asked) {
		t.Fatalf("no confirmation asked: %v", err)
	}
	if !slices.Equal(asked.Indexes, []int{2, 4}) || asked.Total != 4 || len(asked.Statements) != 2 {
		t.Fatalf("statements %v of %d", asked.Indexes, asked.Total)
	}
	if asked.About != "about c1" || !slices.Equal(asked.OpenedPath, engine.Path{"app", "public"}) {
		t.Fatalf("about %v, path %v", asked.About, asked.OpenedPath)
	}
	asked.OpenedPath[0] = "changed"
	if !slices.Equal(k.OpenedPath(), engine.Path{"app", "public"}) || k.About() != "about c1" {
		t.Fatalf("the console's path is %v", k.OpenedPath())
	}
}

// What the confirmation answer repeats of the target counts against the run's
// budget with the statements' texts, so that the answer stays within it.
func TestTheTargetCountsAgainstTheRunsBudget(t *testing.T) {
	reg, _ := registry(t)
	var counted []any
	src := func(id string) (engine.Target, engine.Secrets, any, error) {
		return engine.Target{Driver: coretest.ID, Values: map[string]string{"user": id}},
			engine.Secrets{"password": engine.NewSecret(coretest.Password)}, "about " + id, nil
	}
	w := New(Options{Registry: reg, Source: src, AboutCost: func(about any) int {
		counted = append(counted, about)
		return RunBudget / 2
	}})
	t.Cleanup(func() { _ = w.Close() })
	cid, err := w.NewConsole(context.Background(), "c1", engine.Path{"app"})
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	if !slices.Equal(counted, []any{"about c1"}) {
		t.Fatalf("counted %v", counted)
	}
	// About 0.6 of the budget: it fits alone, not with the target.
	script := "drop '" + strings.Repeat("<", RunBudget/10) + "'"
	if _, err := k.Run(context.Background(), script, "", limits); !errors.Is(err, ErrScriptTooLarge) {
		t.Fatalf("a script that fits only without its target: %v", err)
	}
	// Without the target's cost the same script is asked about.
	w2, _, _ := workspace(t)
	cid, err = w2.NewConsole(context.Background(), "c1", engine.Path{"app"})
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := w2.Console("c1", cid)
	var asked *ConfirmationRequired
	if _, err := k2.Run(context.Background(), script, "", limits); !errors.As(err, &asked) {
		t.Fatalf("the same script with a small target: %v", err)
	}
}

// The same-script case of the review: a console on database a runs "USE b;
// DROP TABLE t". The confirmation shows, with the statements that ask, every
// statement before the last of them that changes the session or a
// transaction, in the script's order; those after it are not shown.
func TestAConfirmationShowsWhatChangesTheSessionBeforeIt(t *testing.T) {
	w, _, _ := workspace(t)
	cid, err := w.NewConsole(context.Background(), "c1", engine.Path{"a"})
	if err != nil {
		t.Fatal(err)
	}
	k, _ := w.Console("c1", cid)
	_, err = k.Run(context.Background(), "set role b; select 1; begin; drop t; insert into u values (1); set x; commit", "", limits)
	var asked *ConfirmationRequired
	if !errors.As(err, &asked) {
		t.Fatalf("no confirmation asked: %v", err)
	}
	var texts []string
	for _, st := range asked.Statements {
		texts = append(texts, st.Text)
	}
	if !slices.Equal(texts, []string{"set role b", "begin", "drop t"}) || !slices.Equal(asked.Indexes, []int{1, 3, 4}) ||
		asked.Total != 7 {
		t.Fatalf("shown %q at %v of %d", texts, asked.Indexes, asked.Total)
	}
	if asked.Statements[0].Effect != engine.EffectSession || asked.Statements[1].Effect != engine.EffectTransaction ||
		asked.Statements[2].Effect != engine.EffectDestructive {
		t.Fatalf("effects: %+v", asked.Statements)
	}
	// A script that asks nothing runs, whatever changes the session in it.
	if _, err := k.Run(context.Background(), "set role b; select 1", "", limits); err != nil {
		t.Fatalf("a script that asks nothing: %v", err)
	}
}
