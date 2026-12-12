package standalone

import (
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
)

// twoClocks is a sign-in whose two clocks the test moves apart: mono stands
// for the monotonic clock (which stands still while the computer sleeps),
// wall for the wall clock.
func twoClocks(t *testing.T) (a *Auth, creds Credentials, s *Session, mono, wall *coretest.Clock) {
	t.Helper()
	a, mono = newAuth(t)
	wall = coretest.NewClock()
	wall.Add(-24 * time.Hour) // the two clocks read differently
	a.wall = wall.Now
	creds, s, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	return a, creds, s, mono, wall
}

// The monotonic clock stands still while the computer sleeps (on Linux and
// macOS), so a sign-in measured by it alone survived a night's sleep. The idle
// time is the larger of the two clocks' differences, in every place that asks:
// the lookup of a request, the current sign-in, the time remaining, the sweep.
func TestIdleTimeCountsTheSleep(t *testing.T) {
	askers := map[string]func(a *Auth, creds Credentials, s *Session) bool{
		"Lookup": func(a *Auth, creds Credentials, _ *Session) bool { return a.Lookup(creds.Cookie, creds.PageKey) == nil },
		"Current": func(a *Auth, _ Credentials, _ *Session) bool {
			return a.Current() == nil
		},
		"Remaining": func(a *Auth, _ Credentials, s *Session) bool { return a.Remaining(s) == 0 },
		"Sweep": func(a *Auth, _ Credentials, s *Session) bool {
			a.Sweep()
			return s.Ended()
		},
	}
	for name, ended := range askers {
		a, creds, s, mono, wall := twoClocks(t)
		mono.Add(time.Minute)
		wall.Add(time.Minute)
		if ended(a, creds, s) {
			t.Fatalf("%s: a sign-in ended after a minute", name)
		}
		// A night's sleep: the wall clock moves eight hours, the
		// monotonic one a second.
		mono.Add(time.Second)
		wall.Add(8 * time.Hour)
		if !ended(a, creds, s) {
			t.Errorf("%s: a sign-in survived a night's sleep", name)
		}
	}
	// What remains counts the sleep too: 15 minutes less the 10 slept.
	a, _, s, mono, wall := twoClocks(t)
	mono.Add(time.Second)
	wall.Add(10 * time.Minute)
	if got := a.Remaining(s); got != 5*time.Minute {
		t.Fatalf("remaining after 10 minutes of sleep: %v", got)
	}
}

// A wall clock set back never lengthens a sign-in: the monotonic clock, which
// nothing sets back, still ends it at its limit. A wall clock set forward ends
// it early, which lets nobody in.
func TestAWallClockSetBackDoesNotLengthenASignIn(t *testing.T) {
	for name, ended := range map[string]func(a *Auth, creds Credentials, s *Session) bool{
		"Lookup":    func(a *Auth, creds Credentials, _ *Session) bool { return a.Lookup(creds.Cookie, creds.PageKey) == nil },
		"Current":   func(a *Auth, _ Credentials, _ *Session) bool { return a.Current() == nil },
		"Remaining": func(a *Auth, _ Credentials, s *Session) bool { return a.Remaining(s) == 0 },
	} {
		a, creds, s, mono, wall := twoClocks(t)
		wall.Add(-time.Hour)
		mono.Add(IdleLimit - time.Second)
		if ended(a, creds, s) {
			t.Fatalf("%s: ended before its limit", name)
		}
		mono.Add(time.Second)
		if !ended(a, creds, s) {
			t.Errorf("%s: a wall clock set back an hour kept the sign-in past its limit", name)
		}

		a, creds, s, _, wall = twoClocks(t)
		wall.Add(IdleLimit)
		if !ended(a, creds, s) {
			t.Errorf("%s: a wall clock set forward past the limit did not end the sign-in", name)
		}
	}
}

// The presence report restarts both clocks' counts.
func TestATouchRestartsBothClocks(t *testing.T) {
	a, creds, s, mono, wall := twoClocks(t)
	mono.Add(10 * time.Minute)
	wall.Add(10 * time.Minute)
	a.Touch(s)
	mono.Add(14 * time.Minute)
	wall.Add(14 * time.Minute)
	if a.Lookup(creds.Cookie, creds.PageKey) != s {
		t.Fatal("a touch did not restart the limit")
	}
}
