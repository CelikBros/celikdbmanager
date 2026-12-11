package standalone

import (
	"errors"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
)

// The wrong passwords since the last right one are counted, and the next right
// sign-in hands out how many there were and when the last one was (by the wall
// clock, in UTC); the right password clears the count. Attempts refused inside
// the gap, without the password looked at, and passwords too long to be one,
// are not counted.
func TestTheNextRightSignInSaysHowManyWrongPasswordsCameBefore(t *testing.T) {
	a, clock := newAuth(t)
	wall := time.Date(2026, 12, 9, 8, 30, 0, 0, time.FixedZone("x", 3*3600))
	a.wall = func() time.Time { return wall.Add(clock.Now().Sub(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))) }
	_, first, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if first.WrongPasswords() != (WrongPasswords{}) {
		t.Fatalf("setup handed out %+v", first.WrongPasswords())
	}
	_, s, err := a.SignIn(adminPassword)
	if err != nil || s.WrongPasswords() != (WrongPasswords{}) {
		t.Fatalf("a sign-in with none before: %+v %v", s.WrongPasswords(), err)
	}
	for i := range 6 {
		clock.Add(time.Minute)
		if _, _, err := a.SignIn("wrong password here"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("wrong password %d: %v", i+1, err)
		}
	}
	last := wall.Add(6 * time.Minute).UTC()
	// Inside the gap: refused unchecked, not counted.
	var le *LockedError
	if _, _, err := a.SignIn("wrong password here"); !errors.As(err, &le) {
		t.Fatalf("inside the gap: %v", err)
	}
	if _, _, err := a.SignIn(string(make([]byte, MaxPasswordBytes+1))); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatal(err)
	}
	clock.Add(time.Minute)
	_, s, err = a.SignIn(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	got := s.WrongPasswords()
	if got.Count != 6 || !got.Last.Equal(last) || got.Last.Location() != time.UTC {
		t.Fatalf("handed out %+v, want 6 at %v", got, last)
	}
	_, s, _ = a.SignIn(adminPassword)
	if s.WrongPasswords() != (WrongPasswords{}) {
		t.Fatalf("the count was not cleared: %+v", s.WrongPasswords())
	}
}

// A store changed outside the program (ErrStoreChanged) is told only for the
// right password. Such an attempt is neither counted as a wrong password nor
// clears the count: the person is not signed in, and the wrong passwords
// before it are still handed out at the next sign-in. It ran the key
// derivation, so the attempt gap runs from it as from any checked attempt,
// of the length the count gives (none under maxFailures wrong passwords).
func TestAStoreChangedOutsideIsNeitherCountedNorClearsTheCount(t *testing.T) {
	a, clock := newAuth(t)
	_, s, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Draft{Name: "main", Driver: coretest.ID, Values: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	spoil := func(name string) {
		a.store.mu.Lock()
		a.store.file.Connections[0].Name = name
		a.store.mu.Unlock()
	}
	var le *LockedError

	// With no wrong password before it: no gap after it either.
	spoil("renamed by hand")
	if _, _, err := a.SignIn(adminPassword); !errors.Is(err, ErrStoreChanged) {
		t.Fatalf("a changed store: %v", err)
	}
	if _, _, err := a.SignIn(adminPassword); !errors.Is(err, ErrStoreChanged) {
		t.Fatalf("again at once: %v", err)
	}

	for i := range maxFailures {
		clock.Add(time.Minute)
		if _, _, err := a.SignIn("wrong password here"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("wrong password %d: %v", i+1, err)
		}
	}
	clock.Add(gapAfter(maxFailures))
	if _, _, err := a.SignIn(adminPassword); !errors.Is(err, ErrStoreChanged) {
		t.Fatalf("a changed store after %d wrong passwords: %v", maxFailures, err)
	}
	// The gap runs again from it, of the same length: the count did not
	// grow.
	if _, _, err := a.SignIn(adminPassword); !errors.As(err, &le) || le.RetryAfter != gapAfter(maxFailures) {
		t.Fatalf("at once after it: %v", err)
	}
	clock.Add(gapAfter(maxFailures))
	spoil("main")
	_, s, err = a.SignIn(adminPassword)
	if err != nil {
		t.Fatalf("the store as written: %v", err)
	}
	if got := s.WrongPasswords().Count; got != maxFailures {
		t.Fatalf("handed out %d wrong passwords, want %d", got, maxFailures)
	}
}
