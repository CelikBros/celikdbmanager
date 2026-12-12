package standalone

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// cheap stands in for the recommended parameters, which take 64 MiB and a
// noticeable time per derivation. The parameters are stored with the key, so
// every path through the code is the same.
var cheap = KDF{Time: 1, MemoryKiB: 64, Threads: 1}

const adminPassword = "correct horse battery"

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestTheRecommendedParametersAreRFC9106s(t *testing.T) {
	// RFC 9106, section 4, second recommended option.
	if RecommendedKDF != (KDF{Time: 3, MemoryKiB: 65536, Threads: 4}) || saltSize != 16 || keySize != 32 {
		t.Fatalf("parameters: %+v, salt %d, key %d", RecommendedKDF, saltSize, keySize)
	}
}

func TestSetUpOnceAndUnlockWithThePasswordOnly(t *testing.T) {
	s, dir := newStore(t)
	if s.IsSetUp() {
		t.Fatal("a new store is set up")
	}
	if _, err := s.Unlock(adminPassword); !errors.Is(err, ErrNotSetUp) {
		t.Fatalf("unlocking a store never set up: %v", err)
	}
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetUp("another password!"); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatalf("a second setup: %v", err)
	}

	reopened, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.IsSetUp() {
		t.Fatal("the setup was not written")
	}
	for _, wrong := range []string{"", "correct horse batter", "Correct horse battery", adminPassword + " "} {
		if _, err := reopened.Unlock(wrong); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("%q unlocked: %v", wrong, err)
		}
	}
	again, err := reopened.Unlock(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	var a, b []byte
	_ = key.use(func(k []byte) error { a = append(a, k...); return nil })
	_ = again.use(func(k []byte) error { b = append(b, k...); return nil })
	if !bytes.Equal(a, b) {
		t.Fatal("the password unwrapped another data key")
	}
}

func TestStoredSecretsAreSealedAndBoundToTheirPlace(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "engine-Pass-4471-zq"
	values := map[string]string{"host": "db.example", "user": "app"}
	one, err := s.Create(key, Draft{Name: "one", Driver: coretest.ID, Values: values,
		Secrets: engine.Secrets{"password": engine.NewSecret(secret), "token": engine.NewSecret("")}})
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.Create(key, Draft{Name: "two", Driver: coretest.ID, Values: values,
		Secrets: engine.Secrets{"password": engine.NewSecret("other-secret-value"), "token": engine.NewSecret("tok-value-1")}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(one.SecretsSet, ",") != "password" {
		t.Fatalf("an empty secret was stored: %v", one.SecretsSet)
	}

	raw, err := os.ReadFile(filepath.Join(dir, StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range []string{secret, "other-secret-value", "tok-value-1", adminPassword} {
		if bytes.Contains(raw, []byte(plain)) || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString([]byte(plain)))) {
			t.Fatalf("the store file holds %q", plain)
		}
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join(dir, StoreFile))
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("the store file has mode %v", info.Mode().Perm())
		}
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".store-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files were left: %v", leftovers)
	}

	target, secrets, err := s.Open(key, one.ID)
	if err != nil {
		t.Fatal(err)
	}
	if secrets["password"].Reveal() != secret || target.Driver != coretest.ID || target.Values["host"] != "db.example" {
		t.Fatalf("opened %+v", target)
	}

	// A sealed value moved to another connection, or to another field of
	// its own, does not open.
	var f storeFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	moved := func(change func(f *storeFile)) error {
		var copyOf storeFile
		_ = json.Unmarshal(raw, &copyOf)
		change(&copyOf)
		s.mu.Lock()
		s.file = copyOf
		s.mu.Unlock()
		_, _, err := s.Open(key, two.ID)
		return err
	}
	if err := moved(func(f *storeFile) {
		f.Connections[1].Secrets["password"] = f.Connections[0].Secrets["password"]
	}); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a secret moved to another connection opened: %v", err)
	}
	if err := moved(func(f *storeFile) {
		f.Connections[1].Secrets["token"] = f.Connections[1].Secrets["password"]
	}); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a secret moved to another field opened: %v", err)
	}
	if err := moved(func(*storeFile) {}); err != nil {
		t.Fatalf("the untouched store does not open: %v", err)
	}

	// With the key dropped nothing opens or seals.
	key.Drop()
	if _, _, err := s.Open(key, one.ID); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("a dropped key opened a secret: %v", err)
	}
	if _, err := s.Create(key, Draft{Name: "x", Driver: coretest.ID, Secrets: engine.Secrets{"password": engine.NewSecret("y")}}); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("a dropped key sealed a secret: %v", err)
	}
	if fmt.Sprintf("%v %+v %s", key, key, key) != "[key] [key] [key]" {
		t.Fatal("a key prints")
	}
}

func TestUpdateKeepsOrClearsSecrets(t *testing.T) {
	s, _ := newStore(t)
	key, _ := s.SetUp(adminPassword)
	values := map[string]string{"host": "db", "user": "u"}
	c, _ := s.Create(key, Draft{Name: "a", Driver: coretest.ID, Values: values,
		Secrets: engine.Secrets{"password": engine.NewSecret("first-secret")}})
	all := map[string]bool{"password": true}

	// A new name alone keeps an absent secret.
	c, err := s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: coretest.ID, Values: map[string]string{"user": "u", "host": "db"}}, all)
	if err != nil || strings.Join(c.SecretsSet, ",") != "password" || c.Name != "b" {
		t.Fatalf("an absent secret was not kept: %+v %v", c, err)
	}
	_, secrets, err := s.Open(key, c.ID)
	if err != nil || secrets["password"].Reveal() != "first-secret" {
		t.Fatalf("the kept secret changed: %v", err)
	}
	// Other values drop it.
	c, _ = s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: coretest.ID, Values: map[string]string{"user": "u", "host": "other"}}, all)
	if len(c.SecretsSet) != 0 {
		t.Fatalf("a secret was kept for other values: %v", c.SecretsSet)
	}
	c, _ = s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: coretest.ID, Values: values, Secrets: engine.Secrets{"password": engine.NewSecret("second")}}, all)
	_, secrets, _ = s.Open(key, c.ID)
	if secrets["password"].Reveal() != "second" {
		t.Fatal("a new secret was not stored")
	}
	c, _ = s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: coretest.ID, Values: values, Secrets: engine.Secrets{"password": engine.NewSecret("")}}, all)
	if len(c.SecretsSet) != 0 {
		t.Fatalf("an empty secret did not clear: %v", c.SecretsSet)
	}
	c, _ = s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: coretest.ID, Values: values, Secrets: engine.Secrets{"password": engine.NewSecret("third")}}, all)
	c, _ = s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: "other", Values: values}, all)
	if len(c.SecretsSet) != 0 {
		t.Fatalf("a secret was kept for another driver: %v", c.SecretsSet)
	}
	c, _ = s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: "other", Values: values, Secrets: engine.Secrets{"password": engine.NewSecret("fourth")}}, all)
	c, _ = s.Update(key, c.ID, c.Version, Draft{Name: "b", Driver: "other", Values: values}, map[string]bool{})
	if len(c.SecretsSet) != 0 {
		t.Fatalf("a secret the driver has no field for was kept: %v", c.SecretsSet)
	}
	// An edit made from an older version is refused and changes nothing:
	// the change made since is not silently undone.
	if c.Version != 9 {
		t.Fatalf("after 8 edits the version is %d, want 9", c.Version)
	}
	before, _ := s.Connection(c.ID)
	if _, err := s.Update(key, c.ID, c.Version-1, Draft{Name: "stale", Driver: "other", Values: values}, all); !errors.Is(err, ErrEditedElsewhere) {
		t.Fatalf("an edit from an older version: %v", err)
	}
	if after, _ := s.Connection(c.ID); after.Name != before.Name || after.Version != before.Version {
		t.Fatalf("a refused edit changed the connection: %+v", after)
	}
	if _, err := s.Update(key, "nope", 1, Draft{}, all); !errors.Is(err, ErrUnknown) {
		t.Fatalf("updating an unknown connection: %v", err)
	}
	if err := s.Delete(key, c.ID); err != nil || len(s.Connections()) != 0 {
		t.Fatalf("delete: %v", err)
	}
	if err := s.Delete(key, c.ID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("deleting twice: %v", err)
	}
}

// The reviewer changed the driver, the host and the port of a record in the
// store file by hand, and its password still opened, to be sent to the other
// host. Two seals hold against it: the list's (listAD), which makes a store
// changed in any field of any connection refuse to open at all, and, below
// it, the secret's own (secretAD), which binds it to its whole record, so that
// a record changed past the list's seal still does not open its password.
func TestARecordChangedOutsideTheProgramDoesNotOpen(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Create(key, Draft{Name: "main", Driver: coretest.ID,
		Values:  map[string]string{"host": "db.example", "port": "5432", "user": "app"},
		Secrets: engine.Secrets{"password": engine.NewSecret("bound-secret-61")}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, StoreFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := func(change func(c *storedConn)) storeFile {
		t.Helper()
		var f storeFile
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		change(&f.Connections[0])
		return f
	}
	// The file changed by hand: the store does not open.
	reopen := func(change func(c *storedConn)) error {
		t.Helper()
		data, _ := json.Marshal(changed(change))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		store, err := OpenStore(dir, cheap)
		if err != nil {
			t.Fatal(err)
		}
		k, err := store.Unlock(adminPassword)
		if err != nil {
			return err
		}
		_, secrets, err := store.Open(k, c.ID)
		if err == nil && secrets["password"].Reveal() != "bound-secret-61" {
			t.Fatal("a secret opened to another value")
		}
		return err
	}
	// The record changed past the list's seal (in memory): its secret does
	// not open.
	opened := func(change func(c *storedConn)) error {
		t.Helper()
		f := changed(change)
		s.mu.Lock()
		s.file = f
		s.mu.Unlock()
		_, secrets, err := s.Open(key, c.ID)
		if err == nil && secrets["password"].Reveal() != "bound-secret-61" {
			t.Fatal("a secret opened to another value")
		}
		return err
	}
	for name, change := range map[string]func(c *storedConn){
		"the driver":      func(c *storedConn) { c.Driver = "other" },
		"the host":        func(c *storedConn) { c.Values["host"] = "attacker.example" },
		"the port":        func(c *storedConn) { c.Values["port"] = "6543" },
		"a value added":   func(c *storedConn) { c.Values["socket"] = "/tmp/elsewhere" },
		"a value removed": func(c *storedConn) { delete(c.Values, "port") },
		"a key renamed":   func(c *storedConn) { c.Values["hos"] = c.Values["host"]; delete(c.Values, "host") },
		"values joined":   func(c *storedConn) { c.Values["host"] = "db.example\x00port"; delete(c.Values, "port") },
	} {
		if err := reopen(change); !errors.Is(err, ErrStoreChanged) {
			t.Errorf("%s changed by hand: %v", name, err)
		}
		if err := opened(change); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s changed past the list's seal: %v", name, err)
		}
	}
	// The name and the version are sealed with the list.
	for name, change := range map[string]func(c *storedConn){
		"the name":    func(c *storedConn) { c.Name = "renamed by hand" },
		"the version": func(c *storedConn) { c.Version = 7 },
	} {
		if err := reopen(change); !errors.Is(err, ErrStoreChanged) {
			t.Errorf("%s changed by hand: %v", name, err)
		}
	}
	if err := reopen(func(*storedConn) {}); err != nil {
		t.Fatalf("the untouched record: %v", err)
	}
	if err := opened(func(*storedConn) {}); err != nil {
		t.Fatalf("the untouched record in memory: %v", err)
	}
}

func TestAStoreOfAnotherFormatIsRefused(t *testing.T) {
	for _, content := range []string{
		`{"format": 3, "key": null, "connections": []}`,
		`{"format": 0, "key": null, "connections": []}`,
		`{"format": 1, "key": null, "connections": [], "list": {"nonce": "", "sealed": ""}}`,
		// Connections, or a list, without a key: changed outside the
		// program (connections are saved only with the key).
		`{"format": 2, "key": null, "connections": [{"id": "a", "name": "n", "version": 1, "driver": "stub", "values": {}, "secrets": {}}]}`,
		`{"format": 1, "key": null, "connections": [{"id": "a", "name": "n", "version": 1, "driver": "stub", "values": {}, "secrets": {}}]}`,
		`{"format": 2, "key": null, "connections": [], "list": {"nonce": "", "sealed": ""}}`,
		`{"format": 2, "key": null, "connections": [], "extra": 1}`,
		`{"format": 2, "key": {"kdf": "argon2id", "params": {"time": 1000000, "memory_kib": 64, "threads": 1}, "salt": "AAAAAAAAAAAAAAAAAAAAAA==", "nonce": "", "sealed": ""}, "connections": []}`,
		`not json`,
	} {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, StoreFile), []byte(content), 0o600)
		if _, err := OpenStore(dir, cheap); err == nil {
			t.Fatalf("a store was opened from %s", content)
		}
	}
}

func newAuth(t *testing.T) (*Auth, *coretest.Clock) {
	t.Helper()
	s, _ := newStore(t)
	clock := coretest.NewClock()
	a := NewAuth(s, clock.Now)
	if a.NewSetupCode() == "" {
		t.Fatal("no setup code for a store not set up")
	}
	return a, clock
}

// setUp sets the password with the setup code in effect.
func setUp(a *Auth, password string) (Credentials, *Session, error) {
	return a.SetUp(a.SetupCode(), password)
}

// closer counts its closes. An ended session's work is closed in the
// background, so a test waits for it (see closedOnce).
type closer struct{ closed atomic.Int32 }

func (c *closer) Close() error { c.closed.Add(1); return nil }

// closedOnce waits, at most 5 seconds, until c was closed, and reports whether
// it was closed exactly once.
func (c *closer) closedOnce() bool {
	deadline := time.Now().Add(5 * time.Second)
	for c.closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return c.closed.Load() == 1
}

func TestSetupNeedsTheCodeMadeAtStart(t *testing.T) {
	s, _ := newStore(t)
	a := NewAuth(s, nil)
	if _, _, err := a.SetUp("", adminPassword); !errors.Is(err, ErrWrongSetupCode) {
		t.Fatalf("setup before any code was made: %v", err)
	}
	code := a.NewSetupCode()
	if !regexp.MustCompile(`^[2-9A-HJ-NP-Z]{5}(-[2-9A-HJ-NP-Z]{5}){3}$`).MatchString(code) {
		t.Fatalf("the code %q is not four groups of five characters without look-alikes", code)
	}
	if a.SetupCode() != code {
		t.Fatal("the code in effect is another")
	}
	wrong := []byte(code)
	wrong[0] = map[bool]byte{true: '2', false: '3'}[wrong[0] != '2']
	for _, bad := range []string{"", string(wrong), code[:len(code)-1], code + "2", strings.ReplaceAll(code, "-", "")[1:]} {
		// The password is not looked at: a short one is not reported.
		if _, _, err := a.SetUp(bad, "short"); !errors.Is(err, ErrWrongSetupCode) {
			t.Fatalf("setup with code %q: %v", bad, err)
		}
	}
	if s.IsSetUp() {
		t.Fatal("a refused setup set the password")
	}
	// A new code replaces the old one.
	old := code
	code = a.NewSetupCode()
	if code == old {
		t.Fatal("the same code twice")
	}
	if _, _, err := a.SetUp(old, adminPassword); !errors.Is(err, ErrWrongSetupCode) {
		t.Fatalf("an old code was taken: %v", err)
	}
	// Typed in lower case, with spaces for dashes, it is taken.
	if _, _, err := a.SetUp(strings.ToLower(strings.ReplaceAll(code, "-", " ")), adminPassword); err != nil {
		t.Fatalf("the right code: %v", err)
	}
	if a.SetupCode() != "" || a.NewSetupCode() != "" {
		t.Fatal("a setup code outlived the setup")
	}
	if _, _, err := a.SetUp(code, adminPassword); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatalf("a second setup: %v", err)
	}
	// After a restart of a store that is set up, no code is made.
	again := NewAuth(s, nil)
	if again.NewSetupCode() != "" {
		t.Fatal("a code was made for a store that is set up")
	}
}

// SetUpWithoutCode keeps every rule of SetUp but the code: the password's
// bounds, the code dropped and its file's function called, and the refusal of
// a second setup by either way.
func TestSetupWithoutTheCodeKeepsEveryOtherRule(t *testing.T) {
	a, _ := newAuth(t)
	code := a.SetupCode()
	done := 0
	a.WhenSetUp(func() { done++ })
	if _, _, err := a.SetUpWithoutCode(strings.Repeat("x", MaxPasswordBytes+1)); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("a password too long: %v", err)
	}
	if _, _, err := a.SetUpWithoutCode("elevenchars"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("a password too short: %v", err)
	}
	if a.Store().IsSetUp() || done != 0 || a.SetupCode() != code {
		t.Fatal("a refused setup without the code changed something")
	}
	creds, sess, err := a.SetUpWithoutCode(adminPassword)
	if err != nil || sess == nil || len(creds.Cookie) != 43 || len(creds.PageKey) != 43 {
		t.Fatalf("setup without the code: %v", err)
	}
	if !a.Store().IsSetUp() || done != 1 || a.SetupCode() != "" {
		t.Fatalf("after setup: set up %v, function called %d times, code %q", a.Store().IsSetUp(), done, a.SetupCode())
	}
	if a.Lookup(creds.Cookie, creds.PageKey) != sess {
		t.Fatal("setup without the code did not sign in")
	}
	if _, _, err := a.SetUpWithoutCode("another long password"); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatalf("a second setup without the code: %v", err)
	}
	if _, _, err := a.SetUp(code, "another long password"); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatalf("a second setup with the old code: %v", err)
	}
	if done != 1 {
		t.Fatalf("the function was called %d times", done)
	}
	if _, _, err := a.SignIn(adminPassword); err != nil {
		t.Fatalf("the password set without the code does not sign in: %v", err)
	}
}

func TestSetupCodesAreEvenlyDrawn(t *testing.T) {
	s, _ := newStore(t)
	a := NewAuth(s, nil)
	counts := map[rune]int{}
	seen := map[string]bool{}
	const n = 2000
	for range n {
		code := a.NewSetupCode()
		if seen[code] {
			t.Fatal("a code came twice")
		}
		seen[code] = true
		for _, c := range strings.ReplaceAll(code, "-", "") {
			counts[c]++
		}
	}
	if len(counts) != 32 {
		t.Fatalf("%d different characters, want 32", len(counts))
	}
	// 40,000 characters, 1,250 expected for each; a bias of a bit or a
	// missing one shows far outside this band.
	for c, k := range counts {
		if k < 1000 || k > 1500 {
			t.Errorf("%q came %d times", c, k)
		}
	}
}

// The rules of a new password: at least 12 characters (counted as characters,
// not bytes), and at least 5 different ones; one character repeated and a few
// in turn are refused, each with its own reason. There is no list of common
// passwords.
func TestThePasswordRules(t *testing.T) {
	a, _ := newAuth(t)
	for _, c := range []struct {
		password string
		want     error
	}{
		{"", ErrPasswordTooShort},
		{"elevenchars", ErrPasswordTooShort},
		{"çok kısa şş", ErrPasswordTooShort},
		{"aaaaaaaaaaaa", ErrPasswordOneCharacter},
		{"şşşşşşşşşşşşşşşşşşşş", ErrPasswordOneCharacter},
		{"abababababab", ErrPasswordFewCharacters},
		{"abcdabcdabcd", ErrPasswordFewCharacters},
		{"şçöüşçöüşçöü", ErrPasswordFewCharacters},
	} {
		if _, _, err := setUp(a, c.password); !errors.Is(err, c.want) {
			t.Fatalf("%q: %v, want %v", c.password, err, c.want)
		}
		if a.Store().IsSetUp() {
			t.Fatalf("%q set the password", c.password)
		}
	}
	// Twelve characters, five of them different, in fewer than twelve
	// letters of the Latin alphabet; a common word is not refused.
	if err := checkNewPassword("password1234"); err != nil {
		t.Fatalf("a password of nine different characters: %v", err)
	}
	if _, _, err := setUp(a, "şçöüğşçöüğşç"); err != nil {
		t.Fatalf("twelve characters, five different, were refused: %v", err)
	}
	if _, _, err := setUp(a, adminPassword); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatalf("a second setup: %v", err)
	}
}

// A password longer than 1024 bytes is refused before anything else: before
// the setup code is looked at, before the attempt lock, without a key
// derivation, and without counting as a wrong password.
func TestAPasswordOver1024BytesIsRefusedFirst(t *testing.T) {
	a, _ := newAuth(t)
	long := strings.Repeat("x", MaxPasswordBytes+1)
	if _, _, err := a.SetUp("not the code", long); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("setup with a long password and a wrong code: %v", err)
	}
	if _, _, err := setUp(a, strings.Repeat("abcdefgh", MaxPasswordBytes/8)); err != nil {
		t.Fatalf("1024 bytes were refused: %v", err)
	}
	derived := countDerivations(a)
	// The attempt lock is held by somebody else: a long password does not
	// wait for it.
	a.attempt.Lock()
	done := make(chan error, 1)
	go func() {
		_, _, err := a.SignIn(long)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrPasswordTooLong) {
			t.Fatalf("a long password: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a long password waited for the attempt lock")
	}
	a.attempt.Unlock()
	for range maxFailures + 1 {
		_, _, _ = a.SignIn(long)
	}
	if *derived != 0 || a.failures != 0 {
		t.Fatalf("%d derivations, %d failures counted for long passwords", *derived, a.failures)
	}
}

// countDerivations makes the sign-in count the key derivations it runs.
func countDerivations(a *Auth) *int {
	n := new(int)
	a.unlock = func(password string) (*DataKey, error) {
		*n++
		return a.store.Unlock(password)
	}
	return n
}

func TestSignInAttemptsAreLimited(t *testing.T) {
	a, clock := newAuth(t)
	if _, _, err := a.SignIn(adminPassword); !errors.Is(err, ErrNotSetUp) {
		t.Fatalf("signing in before setup: %v", err)
	}
	if _, _, err := setUp(a, adminPassword); err != nil {
		t.Fatal(err)
	}
	derived := countDerivations(a)
	wrong := func() error {
		_, _, err := a.SignIn("wrong password here")
		return err
	}
	locked := func(want time.Duration) {
		t.Helper()
		before := *derived
		_, _, err := a.SignIn(adminPassword)
		var le *LockedError
		if !errors.As(err, &le) || le.RetryAfter != want {
			t.Fatalf("want locked for %v: %v", want, err)
		}
		if *derived != before {
			t.Fatal("an attempt inside the wait ran the key derivation")
		}
	}
	for i := 1; i <= 5; i++ {
		if err := wrong(); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Five wrong: the next attempt waits for the gap, even with the right
	// password, and nothing is derived for it.
	locked(3 * time.Second)
	clock.Add(time.Second)
	locked(2 * time.Second)
	clock.Add(2 * time.Second)
	// After the gap an attempt is taken; each wrong one more doubles the
	// gap, up to a minute, never longer.
	for _, gap := range []time.Duration{6, 12, 24, 48, 60, 60, 60, 60} {
		gap *= time.Second
		if err := wrong(); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("after the wait: %v", err)
		}
		locked(gap)
		clock.Add(gap - time.Millisecond)
		locked(time.Millisecond)
		clock.Add(time.Millisecond)
	}
	if *derived != 13 {
		t.Fatalf("%d derivations for 13 attempts that were taken", *derived)
	}
	if _, _, err := a.SignIn(adminPassword); err != nil {
		t.Fatalf("the right password after the wait: %v", err)
	}
	// The right password cleared the count.
	for i := 1; i <= 4; i++ {
		_ = wrong()
	}
	if _, _, err := a.SignIn(adminPassword); err != nil {
		t.Fatalf("four wrong passwords after a right one locked: %v", err)
	}
	for i := 1; i <= 5; i++ {
		_ = wrong()
	}
	locked(3 * time.Second)
}

// The gap after n wrong passwords in a row: none before the fifth, then 3
// seconds doubling to a cap of a minute, which no count passes.
func TestTheGapGrowsToItsCap(t *testing.T) {
	want := map[int]time.Duration{0: 0, 4: 0, 5: 3 * time.Second, 6: 6 * time.Second, 7: 12 * time.Second,
		8: 24 * time.Second, 9: 48 * time.Second, 10: time.Minute, 11: time.Minute, 1000: time.Minute, 1 << 40: time.Minute}
	for n, gap := range want {
		if got := gapAfter(n); got != gap {
			t.Errorf("after %d wrong passwords: %v, want %v", n, got, gap)
		}
	}
}

// retryAfter is the wait the API tells: whole seconds, rounded up.
func retryAfter(err error) time.Duration {
	var le *LockedError
	if !errors.As(err, &le) {
		return 0
	}
	return (le.RetryAfter + time.Second - 1) / time.Second * time.Second
}

// The reviewer kept the right password refused for a whole simulated day with
// about 96 wrong attempts: one every 15 minutes renewed a lock that had grown
// to 15 minutes. Wrong attempts now cost the person at most one gap, and the
// gap is at most a minute, however many wrong attempts came before.
func TestWrongAttemptsNowAndThenNeverKeepThePersonOut(t *testing.T) {
	for _, every := range []time.Duration{15 * time.Minute, 5 * time.Minute, 2 * time.Minute, 61 * time.Second} {
		worst := time.Duration(0)
		// The person comes at every half second of the first 75 seconds
		// of the attacker's cycle (a gap is at most 60), and on a refusal
		// waits as told and tries again.
		for phase := time.Duration(0); phase < min(every, 75*time.Second); phase += 500 * time.Millisecond {
			a, clock := newAuth(t)
			if _, _, err := setUp(a, adminPassword); err != nil {
				t.Fatal(err)
			}
			start := clock.Now()
			attacker := start
			// The attacker has sent many wrong passwords already: the gap
			// is at its cap.
			a.failures = 1000
			_, _, _ = a.SignIn("wrong password here")
			person := start.Add(phase)
			tries := 0
			for {
				// The next event; at the same moment the attacker goes
				// first, which is the worst case for the person.
				if !attacker.After(person) {
					clock.Add(attacker.Sub(clock.Now()))
					_, _, _ = a.SignIn("wrong password here")
					attacker = attacker.Add(every)
					continue
				}
				clock.Add(person.Sub(clock.Now()))
				tries++
				_, _, err := a.SignIn(adminPassword)
				if err == nil {
					worst = max(worst, clock.Now().Sub(start.Add(phase)))
					break
				}
				if tries > 10 {
					t.Fatalf("one wrong attempt every %v keeps the right password out: %v", every, err)
				}
				person = person.Add(retryAfter(err))
			}
		}
		if worst > maxGap {
			t.Errorf("one wrong attempt every %v kept the person waiting %v", every, worst)
		}
		t.Logf("one wrong attempt every %v: the person waited at most %v", every, worst)
	}
}

// However many attempts come, at most one key derivation runs per gap, and the
// gap grows to a minute: the bound on guessing is 1,440 a day.
func TestAFloodGetsOneGuessPerGap(t *testing.T) {
	a, clock := newAuth(t)
	if _, _, err := setUp(a, adminPassword); err != nil {
		t.Fatal(err)
	}
	derived := countDerivations(a)
	for range 30000 {
		_, _, _ = a.SignIn("wrong password here")
		clock.Add(time.Millisecond)
	}
	// 5 before the limit, then after 3, 6 and 12 seconds (at 3, 9 and 21
	// seconds of the 30).
	if *derived != 5+3 {
		t.Fatalf("%d key derivations in 30 seconds", *derived)
	}
	// A day of one attempt a second: one a minute once the gap is at its
	// cap.
	for range 24 * 60 * 60 {
		_, _, _ = a.SignIn("wrong password here")
		clock.Add(time.Second)
	}
	if day := *derived - 8; day < 1430 || day > 1441 {
		t.Fatalf("%d key derivations in a day", day)
	}
}

func TestTheSessionNeedsBothValuesAndKeepsOnlyTheirHashes(t *testing.T) {
	a, _ := newAuth(t)
	creds, s, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]struct {
		value string
		hash  [32]byte
	}{"cookie": {creds.Cookie, s.cookie}, "page key": {creds.PageKey, s.page}} {
		raw, err := base64.RawURLEncoding.DecodeString(v.value)
		if err != nil || len(raw) != 32 {
			t.Fatalf("the %s is not 32 random bytes: %v", name, err)
		}
		if v.hash != sha256.Sum256(raw) {
			t.Fatalf("the session does not keep the %s's SHA-256", name)
		}
	}
	if creds.Cookie == creds.PageKey {
		t.Fatal("the two values are the same")
	}
	if a.Lookup(creds.Cookie, creds.PageKey) != s {
		t.Fatal("the values do not find their session")
	}
	cookie, page := creds.Cookie, creds.PageKey
	for _, bad := range [][2]string{
		{cookie, ""}, {"", page}, {page, cookie}, {cookie, cookie}, {page, page},
		{cookie[:len(cookie)-1], page}, {cookie, page + "A"},
		{base64.RawURLEncoding.EncodeToString(s.cookie[:]), base64.RawURLEncoding.EncodeToString(s.page[:])},
	} {
		if a.Lookup(bad[0], bad[1]) != nil {
			t.Fatalf("%q found the session", bad)
		}
	}
}

func TestANewSignInEndsTheOldOne(t *testing.T) {
	a, _ := newAuth(t)
	first, s1, _ := setUp(a, adminPassword)
	c := &closer{}
	s1.Attach(c)
	second, s2, err := a.SignIn(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if a.Lookup(first.Cookie, first.PageKey) != nil || a.Lookup(second.Cookie, second.PageKey) != s2 {
		t.Fatal("the old token still works, or the new does not")
	}
	if !s1.Ended() || !c.closedOnce() {
		t.Fatal("the old session's work was not closed")
	}
	if _, _, err := s1.Resolve("x"); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("the old session's key still works: %v", err)
	}
}

func TestAnIdleSessionEnds(t *testing.T) {
	a, clock := newAuth(t)
	creds, s, _ := setUp(a, adminPassword)
	c := &closer{}
	s.Attach(c)
	lookup := func() *Session { return a.Lookup(creds.Cookie, creds.PageKey) }

	clock.Add(14 * time.Minute)
	if lookup() == nil {
		t.Fatal("ended before its limit")
	}
	if got := a.Remaining(s); got != time.Minute {
		t.Fatalf("remaining %v", got)
	}
	a.Touch(s)
	clock.Add(14 * time.Minute)
	a.Sweep()
	if lookup() == nil {
		t.Fatal("a touch did not restart the limit")
	}
	// Looking up is not activity.
	clock.Add(time.Minute)
	a.Sweep()
	if lookup() != nil || !s.Ended() || !c.closedOnce() {
		t.Fatal("the session outlived its limit")
	}
	if _, _, err := s.Resolve("x"); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("the key outlived the session: %v", err)
	}
	// Something attached after the end is closed at once.
	late := &closer{}
	s.Attach(late)
	if !late.closedOnce() {
		t.Fatal("work attached to an ended session was kept")
	}
}
