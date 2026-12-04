package work

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A confirmation is spent by the run it was sent with, once the console has
// taken that run, whatever becomes of it: sent again, the same token confirms
// nothing, and the script is asked about again (the eighth review: a confirmed
// run stopped while its place was asked left its token good, and the same
// script and token then ran unasked). Each case would let the old token run
// the script if it were not spent: the place is back to the one it signed.
func TestAConfirmationIsSpentByTheRunItWasSentWith(t *testing.T) {
	for _, c := range []struct {
		name string
		// spend sends the confirmed run once and checks that it did not
		// run; it puts the console back as it was when the token was given.
		spend func(t *testing.T, k *Console, ec *coretest.Console, d coretest.Driver, token string)
	}{
		{"stopped while its place is asked", func(t *testing.T, k *Console, ec *coretest.Console, d coretest.Driver, token string) {
			release := d.HoldPlace()
			done := make(chan error, 1)
			go func() {
				_, err := k.Run(context.Background(), "drop t", token, limits)
				done <- err
			}()
			waitFor(t, "the place to be asked", func() bool { return d.HeldPlaces() == 1 })
			k.Stop()
			if err := <-done; engine.CodeOf(err) != engine.CodeStopped {
				t.Fatalf("the stopped run: %v", err)
			}
			release()
		}},
		{"its request ended while its place is asked", func(t *testing.T, k *Console, ec *coretest.Console, d coretest.Driver, token string) {
			release := d.HoldPlace()
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				_, err := k.Run(ctx, "drop t", token, limits)
				done <- err
			}()
			waitFor(t, "the place to be asked", func() bool { return d.HeldPlaces() == 1 })
			cancel()
			if err := <-done; engine.CodeOf(err) != engine.CodeStopped {
				t.Fatalf("the ended run: %v", err)
			}
			release()
		}},
		{"its place not the one shown", func(t *testing.T, k *Console, ec *coretest.Console, d coretest.Driver, token string) {
			ec.Move(engine.Place{Path: engine.Path{"elsewhere"}, User: "app"})
			ask(t, k, "drop t", token)
			ec.Move(engine.Place{Path: engine.Path{"a"}, User: "app"})
		}},
		{"its place not known", func(t *testing.T, k *Console, ec *coretest.Console, d coretest.Driver, token string) {
			d.SetPlace(coretest.PlaceFails)
			ask(t, k, "drop t", token)
			d.SetPlace(coretest.PlaceKnown)
		}},
		{"its place not answered in time", func(t *testing.T, k *Console, ec *coretest.Console, d coretest.Driver, token string) {
			k.w.placeTimeout = 100 * time.Millisecond
			release := d.HoldPlace()
			asked := ask(t, k, "drop t", token)
			if asked.Where.Unknown != PlaceError {
				t.Fatalf("the place: %+v", asked.Where)
			}
			release()
			k.w.placeTimeout = engine.PlaceTimeout
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			k, ec, d := placeConsole(t, engine.Path{"a"})
			ec.Move(engine.Place{Path: engine.Path{"a"}, User: "app"})
			first := ask(t, k, "drop t", "")
			c.spend(t, k, ec, d, first.Token)
			if dropped(ec) {
				t.Fatal("the script ran while the token was spent")
			}
			again := ask(t, k, "drop t", first.Token)
			if dropped(ec) {
				t.Fatal("the spent token ran the script")
			}
			// Confirmed anew, it runs.
			if _, err := k.Run(context.Background(), "drop t", again.Token, limits); err != nil || !dropped(ec) {
				t.Fatalf("confirmed anew: %v", err)
			}
		})
	}
}

// A confirmed run that the engine fails spends its token too: it ran.
func TestAConfirmedRunTheEngineFailsSpendsItsToken(t *testing.T) {
	k, ec, _ := placeConsole(t, engine.Path{"a"})
	first := ask(t, k, "fail; drop t", "")
	res, err := k.Run(context.Background(), "fail; drop t", first.Token, limits)
	if err != nil || len(res.Results) != 1 || engine.CodeOf(res.Results[0].Err) != engine.CodeStatement {
		t.Fatalf("the failing run: %+v %v", res, err)
	}
	ask(t, k, "fail; drop t", first.Token)
	if dropped(ec) {
		t.Fatal("the drop ran")
	}
}

// A run the console refuses before it takes it (busy with another run) leaves
// the confirmation as it was: once the other run has ended, the token runs the
// script. The other run here is one that asks for a confirmation of its own
// and carries none, which counts nothing; asking for the same confirmation
// again gives the same token, for the same reason.
func TestARunRefusedBeforeTheConsoleTakesItLeavesTheConfirmation(t *testing.T) {
	k, ec, d := placeConsole(t, engine.Path{"a"})
	first := ask(t, k, "drop t", "")
	if again := ask(t, k, "drop t", ""); again.Token != first.Token {
		t.Fatal("asking again changed the token")
	}
	release := d.HoldPlace()
	other := make(chan error, 1)
	go func() {
		_, err := k.Run(context.Background(), "drop u", "", limits)
		other <- err
	}()
	waitFor(t, "the other run's place to be asked", func() bool { return d.HeldPlaces() == 1 })
	if _, err := k.Run(context.Background(), "drop t", first.Token, limits); !errors.Is(err, ErrBusy) {
		t.Fatalf("while another run runs: %v", err)
	}
	release()
	var asked *ConfirmationRequired
	if err := <-other; !errors.As(err, &asked) {
		t.Fatalf("the other run: %v", err)
	}
	if _, err := k.Run(context.Background(), "drop t", first.Token, limits); err != nil || !dropped(ec) {
		t.Fatalf("the token after the busy refusal: %v", err)
	}
}

// A run without a confirmation that runs ends every token given before it, as
// before: the token is for the console's next run.
func TestARunInBetweenEndsTheConfirmation(t *testing.T) {
	k, ec, _ := placeConsole(t, engine.Path{"a"})
	first := ask(t, k, "drop t", "")
	if _, err := k.Run(context.Background(), "select 1", "", limits); err != nil {
		t.Fatal(err)
	}
	ask(t, k, "drop t", first.Token)
	if dropped(ec) {
		t.Fatal("a token given before another run ran the script")
	}
}
