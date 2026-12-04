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
	if asked.About != "about c1" || !slices.Equal(asked.Path, engine.Path{"app", "public"}) {
		t.Fatalf("about %v, path %v", asked.About, asked.Path)
	}
	asked.Path[0] = "changed"
	if !slices.Equal(k.Path(), engine.Path{"app", "public"}) || k.About() != "about c1" {
		t.Fatalf("the console's path is %v", k.Path())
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
