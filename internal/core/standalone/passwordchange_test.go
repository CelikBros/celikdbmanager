package standalone

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

const newPassword = "another long Password 77"

// withSecrets sets up a store with two connections, one with two secrets, and
// returns it, its folder, the data key and the connections' identifiers.
func withSecrets(t *testing.T) (*Store, string, *DataKey, []string) {
	t.Helper()
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	one, err := s.Create(key, Draft{Name: "one", Driver: coretest.ID, Values: map[string]string{"host": "one.example"},
		Secrets: engine.Secrets{"password": engine.NewSecret("secret-of-one"), "token": engine.NewSecret("token-of-one")}})
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.Create(key, Draft{Name: "two", Driver: coretest.ID, Values: map[string]string{"host": "two.example"}})
	if err != nil {
		t.Fatal(err)
	}
	return s, dir, key, []string{one.ID, two.ID}
}

// opensWith unlocks the store in dir with password and checks that the
// connections and their secrets are whole.
func opensWith(t *testing.T, dir, password string, ids []string) error {
	t.Helper()
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.Unlock(password)
	if err != nil {
		return err
	}
	_, _, secrets, err := s.OpenConnection(key, ids[0])
	if err != nil {
		t.Fatalf("%s: the connection does not open: %v", dir, err)
	}
	if secrets["password"].Reveal() != "secret-of-one" || secrets["token"].Reveal() != "token-of-one" {
		t.Fatalf("%s: the secrets opened to other values", dir)
	}
	if len(s.Connections()) != len(ids) {
		t.Fatalf("%s: %d connections", dir, len(s.Connections()))
	}
	return nil
}

// A password change makes a new data key, seals every secret again under it,
// wraps it under the new password with a new salt, and seals the list: the
// old password opens nothing, the new one everything, and the sign-in's key
// goes on working, now as the new data key.
func TestAPasswordChangeSealsEverythingAgainUnderANewKey(t *testing.T) {
	s, dir, key, ids := withSecrets(t)
	path := filepath.Join(dir, StoreFile)
	var before storeFile
	raw, _ := os.ReadFile(path)
	_ = json.Unmarshal(raw, &before)
	var oldKey []byte
	_ = key.use(func(k []byte) error { oldKey = append(oldKey, k...); return nil })

	if err := s.ChangePassword(key, newPassword); err != nil {
		t.Fatal(err)
	}
	var after storeFile
	raw, _ = os.ReadFile(path)
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(after.Key.Salt, before.Key.Salt) || bytes.Equal(after.Key.Sealed, before.Key.Sealed) {
		t.Fatal("the key was not wrapped anew with a new salt")
	}
	for field, v := range before.Connections[0].Secrets {
		if bytes.Equal(after.Connections[0].Secrets[field].Sealed, v.Sealed) {
			t.Fatalf("the secret %s was not sealed again", field)
		}
	}
	_ = key.use(func(k []byte) error {
		if bytes.Equal(k, oldKey) {
			t.Error("the sign-in's key is the old data key")
		}
		return nil
	})
	if err := opensWith(t, dir, adminPassword, ids); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("the old password: %v", err)
	}
	if err := opensWith(t, dir, newPassword, ids); err != nil {
		t.Fatalf("the new password: %v", err)
	}
	// The sign-in's key opens and saves, under the new data key.
	if _, _, secrets, err := s.OpenConnection(key, ids[0]); err != nil || secrets["password"].Reveal() != "secret-of-one" {
		t.Fatalf("the sign-in's key after the change: %v", err)
	}
	if _, err := s.Create(key, Draft{Name: "three", Driver: coretest.ID, Values: map[string]string{},
		Secrets: engine.Secrets{"password": engine.NewSecret("secret-of-three")}}); err != nil {
		t.Fatal(err)
	}
	if err := opensWith(t, dir, newPassword, append(ids, "three")); err != nil {
		t.Fatal(err)
	}
	// The parameters are the ones the store was opened with.
	if after.Key.Params != cheap {
		t.Fatalf("the parameters %+v", after.Key.Params)
	}
}

// Any other key of the store (an ended sign-in's, say) opens, saves and
// deletes nothing once the data key has changed: what it sealed would not open
// under the new one.
func TestAnOldDataKeyWritesNothingAfterAPasswordChange(t *testing.T) {
	s, dir, key, ids := withSecrets(t)
	other, err := s.Unlock(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePassword(key, newPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(other, Draft{Name: "x", Driver: coretest.ID, Values: map[string]string{}}); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("a save with the old key: %v", err)
	}
	if _, err := s.Update(other, ids[1], 1, Draft{Name: "y", Driver: coretest.ID, Values: map[string]string{}}, nil); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("an edit with the old key: %v", err)
	}
	if err := s.Delete(other, ids[1]); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("a deletion with the old key: %v", err)
	}
	if _, _, _, err := s.OpenConnection(other, ids[0]); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("an opening with the old key: %v", err)
	}
	if err := s.ChangePassword(other, "a third Password 99"); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("a change with the old key: %v", err)
	}
	if err := opensWith(t, dir, newPassword, ids); err != nil {
		t.Fatal(err)
	}
}

// copyDir copies the files of a folder, as a crash would leave them.
func copyDir(t *testing.T, from, to string) {
	t.Helper()
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(from, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A crash at any step of the change's write leaves a store that opens, with
// the old password or with the new one, never with neither: the folder as the
// crash leaves it (the temporary file included) is copied at each step and
// opened. Until the replace the old store is in place and the store in memory
// is unchanged: the old password and the sign-in's key still work.
func TestAPasswordChangeCrashedAtAnyStepLeavesAStoreThatOpens(t *testing.T) {
	for _, at := range writeSteps {
		t.Run(at, func(t *testing.T) {
			if at == "flush-directory" && runtime.GOOS == "windows" {
				t.Skip("on Windows the replace is written through, and no folder is flushed")
			}
			s, dir, key, ids := withSecrets(t)
			crashed := t.TempDir()
			crash := errors.New("crashed")
			ran := false
			writeStep = func(step string) error {
				if step != at {
					return nil
				}
				ran = true
				copyDir(t, dir, crashed)
				return crash
			}
			err := s.ChangePassword(key, newPassword)
			writeStep = nil
			if !ran {
				t.Fatalf("the step %s never ran", at)
			}
			replaced := at == "flush-directory"
			if replaced != (err == nil) {
				t.Fatalf("the change after a crash at %s: %v", at, err)
			}
			oldOpens := opensWith(t, crashed, adminPassword, ids) == nil
			newOpens := opensWith(t, crashed, newPassword, ids) == nil
			if oldOpens == newOpens {
				t.Fatalf("a crash at %s: the old password opens %v, the new one %v", at, oldOpens, newOpens)
			}
			if newOpens != replaced {
				t.Fatalf("a crash at %s left the new store %v", at, newOpens)
			}
			// What the program goes on with.
			want := adminPassword
			if replaced {
				want = newPassword
			}
			if err := opensWith(t, dir, want, ids); err != nil {
				t.Fatalf("after a crash at %s the folder does not open with %q: %v", at, want, err)
			}
			if _, err := s.Unlock(want); err != nil {
				t.Fatalf("after a crash at %s the store in memory does not open with %q: %v", at, want, err)
			}
			if _, _, _, err := s.OpenConnection(key, ids[0]); err != nil {
				t.Fatalf("after a crash at %s the sign-in's key: %v", at, err)
			}
			if leftovers, _ := filepath.Glob(filepath.Join(dir, ".store-*")); !replaced && len(leftovers) != 0 {
				t.Fatalf("a failed write left %v", leftovers)
			}
		})
	}
}

// The sign-in's side of a change: the present password is checked as a
// sign-in's is, the new one is held to the rules of setup, the sign-in goes on
// with the same values, and the next sign-in needs the new password.
func TestAPasswordChangeFromTheSignIn(t *testing.T) {
	a, _ := newAuth(t)
	creds, sess, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	c, err := sess.Create(Draft{Name: "one", Driver: coretest.ID, Values: map[string]string{},
		Secrets: engine.Secrets{"password": engine.NewSecret("secret-of-one")}})
	if err != nil {
		t.Fatal(err)
	}
	derived := countDerivations(a)

	// The new password's rules come first, and cost no derivation.
	for next, want := range map[string]error{
		"short":                               ErrPasswordTooShort,
		strings.Repeat("a", 20):               ErrPasswordOneCharacter,
		strings.Repeat("ab", 10):              ErrPasswordFewCharacters,
		strings.Repeat("abcdef", 200):         ErrPasswordTooLong,
		strings.Repeat("x", MaxPasswordBytes): ErrPasswordOneCharacter,
	} {
		_, err := a.ChangePassword(sess, adminPassword, next)
		var np *NewPasswordError
		if !errors.As(err, &np) || !errors.Is(err, want) {
			t.Fatalf("a new password %.20q: %v, want %v", next, err, want)
		}
	}
	// A present password too long is refused first, and is not counted.
	if _, err := a.ChangePassword(sess, strings.Repeat("x", MaxPasswordBytes+1), newPassword); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("a present password too long: %v", err)
	}
	var np *NewPasswordError
	if _, err := a.ChangePassword(sess, strings.Repeat("x", MaxPasswordBytes+1), newPassword); errors.As(err, &np) {
		t.Fatal("the present password's error was given as the new one's")
	}
	if *derived != 0 || a.failures != 0 {
		t.Fatalf("%d derivations, %d failures for refused new passwords", *derived, a.failures)
	}
	// A wrong present password is counted as a sign-in's.
	if _, err := a.ChangePassword(sess, "not the password", newPassword); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("a wrong present password: %v", err)
	}
	if *derived != 1 || a.failures != 1 {
		t.Fatalf("%d derivations, %d failures for a wrong present password", *derived, a.failures)
	}
	if !a.Store().IsSetUp() || a.Lookup(creds.Cookie, creds.PageKey) != sess {
		t.Fatal("a refused change touched the sign-in")
	}

	wrong, err := a.ChangePassword(sess, adminPassword, newPassword)
	if err != nil {
		t.Fatal(err)
	}
	if wrong.Count != 1 || wrong.Last.IsZero() {
		t.Fatalf("the change handed out %+v", wrong)
	}
	if a.failures != 0 {
		t.Fatal("the right present password did not clear the count")
	}
	// The sign-in goes on with the same values, and its key opens the
	// secrets sealed again.
	if a.Lookup(creds.Cookie, creds.PageKey) != sess || sess.Ended() {
		t.Fatal("the sign-in that made the change was ended")
	}
	if _, secrets, err := sess.Resolve(c.ID); err != nil || secrets["password"].Reveal() != "secret-of-one" {
		t.Fatalf("the sign-in's key after the change: %v", err)
	}
	if _, _, err := a.SignIn(adminPassword); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("the old password after the change: %v", err)
	}
	creds2, sess2, err := a.SignIn(newPassword)
	if err != nil {
		t.Fatalf("the new password: %v", err)
	}
	// That sign-in ended the one before, which can change nothing now.
	if a.Lookup(creds.Cookie, creds.PageKey) != nil || a.Lookup(creds2.Cookie, creds2.PageKey) != sess2 || !sess.Ended() {
		t.Fatal("the sign-in before was not ended")
	}
	if _, err := a.ChangePassword(sess, newPassword, "a third Password 99"); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("a change from an ended sign-in: %v", err)
	}
	// Refused before any password is checked: no derivation, nothing counted.
	derived = countDerivations(a)
	if _, err := a.ChangePassword(sess, "not the password", "a third Password 99"); !errors.Is(err, ErrKeyDropped) ||
		*derived != 0 || a.failures != 0 {
		t.Fatalf("a wrong password from an ended sign-in: %v, %d derivations, %d failures", err, *derived, a.failures)
	}
	if _, secrets, err := sess2.Resolve(c.ID); err != nil || secrets["password"].Reveal() != "secret-of-one" {
		t.Fatalf("the new sign-in: %v", err)
	}
}

// The present password of a change counts against the sign-in's attempt
// limit, and the limit holds for it: inside the gap it is refused without the
// key derivation, even when it is right.
func TestAPasswordChangeKeepsTheAttemptLimit(t *testing.T) {
	a, clock := newAuth(t)
	_, sess, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	derived := countDerivations(a)
	for range maxFailures {
		if _, _, err := a.SignIn("wrong password here"); !errors.Is(err, ErrWrongPassword) {
			t.Fatal(err)
		}
	}
	var le *LockedError
	if _, err := a.ChangePassword(sess, adminPassword, newPassword); !errors.As(err, &le) || le.RetryAfter != 3*time.Second {
		t.Fatalf("a change inside the gap: %v", err)
	}
	if *derived != maxFailures {
		t.Fatalf("a change inside the gap ran the derivation (%d)", *derived)
	}
	clock.Add(3 * time.Second)
	if _, err := a.ChangePassword(sess, "wrong again", newPassword); !errors.Is(err, ErrWrongPassword) {
		t.Fatal(err)
	}
	if _, err := a.ChangePassword(sess, adminPassword, newPassword); !errors.As(err, &le) || le.RetryAfter != 6*time.Second {
		t.Fatalf("after a sixth wrong password, through the change: %v", err)
	}
	clock.Add(6 * time.Second)
	wrong, err := a.ChangePassword(sess, adminPassword, newPassword)
	if err != nil || wrong.Count != maxFailures+1 {
		t.Fatalf("the change after the wait: %+v %v", wrong, err)
	}
}

// One key derivation at a time: a change waits for the attempt lock that setup
// and sign-in take.
func TestAPasswordChangeWaitsForTheAttemptLock(t *testing.T) {
	a, _ := newAuth(t)
	_, sess, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	a.attempt.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := a.ChangePassword(sess, adminPassword, newPassword)
		done <- err
	}()
	select {
	case err := <-done:
		a.attempt.Unlock()
		t.Fatalf("a change ran beside another attempt: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	a.attempt.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A change whose write fails keeps the wrong passwords it would have handed
// out, for the next right password.
func TestAFailedChangeKeepsTheWrongPasswordsCount(t *testing.T) {
	a, _ := newAuth(t)
	_, sess, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = a.SignIn("wrong password here")
	_, _, _ = a.SignIn("wrong password here")
	writeStep = func(string) error { return errors.New("the disk is full") }
	_, err = a.ChangePassword(sess, adminPassword, newPassword)
	writeStep = nil
	if err == nil {
		t.Fatal("a change whose write failed succeeded")
	}
	_, s2, err := a.SignIn(adminPassword)
	if err != nil {
		t.Fatalf("the old password after a failed change: %v", err)
	}
	if s2.WrongPasswords().Count != 2 {
		t.Fatalf("the sign-in after a failed change: %+v", s2.WrongPasswords())
	}
}

// The data key a password change replaces is wiped in place: the array the
// sign-in held is all zero after a change that succeeds. After a change whose
// write is refused at any step, it is the key it was, and still opens the
// secrets.
func TestAPasswordChangeWipesTheOldDataKey(t *testing.T) {
	s, _, key, ids := withSecrets(t)
	old := key.key
	was := *old
	if was == ([keySize]byte{}) {
		t.Fatal("the data key is all zero before any change")
	}
	for _, at := range writeSteps {
		writeStep = func(step string) error {
			if step == at {
				return errors.New("the write stops here")
			}
			return nil
		}
		err := s.ChangePassword(key, newPassword)
		writeStep = nil
		if at == "flush-directory" {
			// Past the replace: the change is made (see write). Start
			// again from a store of the old password.
			if err != nil {
				t.Fatalf("a failure after the replace: %v", err)
			}
			if *old != ([keySize]byte{}) {
				t.Fatal("the change was made and the old key was not wiped")
			}
			s, _, key, ids = withSecrets(t)
			old, was = key.key, *key.key
			continue
		}
		if err == nil {
			t.Fatalf("a change failed at %q was made", at)
		}
		if key.key != old || *old != was {
			t.Fatalf("a change failed at %q changed the key", at)
		}
		if _, secrets, err := s.Open(key, ids[0]); err != nil || secrets["password"].Reveal() != "secret-of-one" {
			t.Fatalf("after a change failed at %q the key does not open the secrets: %v", at, err)
		}
	}
	if err := s.ChangePassword(key, newPassword); err != nil {
		t.Fatal(err)
	}
	if *old != ([keySize]byte{}) {
		t.Fatal("the old data key was not wiped")
	}
	if key.key == old {
		t.Fatal("the sign-in still holds the old key's array")
	}
	if _, secrets, err := s.Open(key, ids[0]); err != nil || secrets["password"].Reveal() != "secret-of-one" {
		t.Fatalf("the new key: %v", err)
	}
}
