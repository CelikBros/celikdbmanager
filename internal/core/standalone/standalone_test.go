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
	"runtime"
	"strings"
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
	c, _ := s.Create(key, Draft{Name: "a", Driver: coretest.ID,
		Secrets: engine.Secrets{"password": engine.NewSecret("first-secret")}})
	all := map[string]bool{"password": true}

	c, err := s.Update(key, c.ID, Draft{Name: "b", Driver: coretest.ID, Values: map[string]string{"user": "u"}}, all)
	if err != nil || strings.Join(c.SecretsSet, ",") != "password" || c.Name != "b" {
		t.Fatalf("an absent secret was not kept: %+v %v", c, err)
	}
	_, secrets, _ := s.Open(key, c.ID)
	if secrets["password"].Reveal() != "first-secret" {
		t.Fatal("the kept secret changed")
	}
	c, _ = s.Update(key, c.ID, Draft{Name: "b", Driver: coretest.ID, Secrets: engine.Secrets{"password": engine.NewSecret("second")}}, all)
	_, secrets, _ = s.Open(key, c.ID)
	if secrets["password"].Reveal() != "second" {
		t.Fatal("a new secret was not stored")
	}
	c, _ = s.Update(key, c.ID, Draft{Name: "b", Driver: coretest.ID, Secrets: engine.Secrets{"password": engine.NewSecret("")}}, all)
	if len(c.SecretsSet) != 0 {
		t.Fatalf("an empty secret did not clear: %v", c.SecretsSet)
	}
	c, _ = s.Update(key, c.ID, Draft{Name: "b", Driver: coretest.ID, Secrets: engine.Secrets{"password": engine.NewSecret("third")}}, all)
	c, _ = s.Update(key, c.ID, Draft{Name: "b", Driver: "other"}, map[string]bool{})
	if len(c.SecretsSet) != 0 {
		t.Fatalf("a secret the new driver has no field for was kept: %v", c.SecretsSet)
	}
	if _, err := s.Update(key, "nope", Draft{}, all); !errors.Is(err, ErrUnknown) {
		t.Fatalf("updating an unknown connection: %v", err)
	}
	if err := s.Delete(c.ID); err != nil || len(s.Connections()) != 0 {
		t.Fatalf("delete: %v", err)
	}
	if err := s.Delete(c.ID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("deleting twice: %v", err)
	}
}

func TestAStoreOfAnotherFormatIsRefused(t *testing.T) {
	for _, content := range []string{
		`{"format": 2, "key": null, "connections": []}`,
		`{"format": 1, "key": null, "connections": [], "extra": 1}`,
		`{"format": 1, "key": {"kdf": "argon2id", "params": {"time": 1000000, "memory_kib": 64, "threads": 1}, "salt": "AAAAAAAAAAAAAAAAAAAAAA==", "nonce": "", "sealed": ""}, "connections": []}`,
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
	return NewAuth(s, clock.Now), clock
}

type closer struct{ closed int }

func (c *closer) Close() error { c.closed++; return nil }

func TestThePasswordRuleIsLengthOnly(t *testing.T) {
	a, _ := newAuth(t)
	for _, short := range []string{"", "elevenchars", "çok kısa şş"} {
		if _, _, err := a.SetUp(short); !errors.Is(err, ErrPasswordTooShort) {
			t.Fatalf("%q was taken: %v", short, err)
		}
	}
	// Twelve characters, in fewer than twelve letters of the Latin alphabet.
	if _, _, err := a.SetUp("şşşşşşşşşşşş"); err != nil {
		t.Fatalf("twelve characters were refused: %v", err)
	}
	if _, _, err := a.SetUp(adminPassword); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatalf("a second setup: %v", err)
	}
}

func TestSignInAttemptsAreLimited(t *testing.T) {
	a, clock := newAuth(t)
	if _, _, err := a.SignIn(adminPassword); !errors.Is(err, ErrNotSetUp) {
		t.Fatalf("signing in before setup: %v", err)
	}
	if _, _, err := a.SetUp(adminPassword); err != nil {
		t.Fatal(err)
	}
	wrong := func() error {
		_, _, err := a.SignIn("wrong password here")
		return err
	}
	locked := func(want time.Duration) {
		t.Helper()
		_, _, err := a.SignIn(adminPassword)
		var le *LockedError
		if !errors.As(err, &le) || le.RetryAfter != want {
			t.Fatalf("want locked for %v: %v", want, err)
		}
	}
	for i := 1; i <= 4; i++ {
		if err := wrong(); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if err := wrong(); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("the fifth attempt: %v", err)
	}
	// Five wrong: even the right password is refused for a minute.
	locked(time.Minute)
	clock.Add(30 * time.Second)
	locked(30 * time.Second)
	clock.Add(30 * time.Second)
	// Each further wrong password doubles the wait, up to 15 minutes.
	for _, want := range []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		if err := wrong(); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("after the wait: %v", err)
		}
		locked(want)
		clock.Add(want)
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
}

func TestTheSessionNeedsBothValuesAndKeepsOnlyTheirHashes(t *testing.T) {
	a, _ := newAuth(t)
	creds, s, err := a.SetUp(adminPassword)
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
	first, s1, _ := a.SetUp(adminPassword)
	c := &closer{}
	s1.Attach(c)
	second, s2, err := a.SignIn(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if a.Lookup(first.Cookie, first.PageKey) != nil || a.Lookup(second.Cookie, second.PageKey) != s2 {
		t.Fatal("the old token still works, or the new does not")
	}
	if c.closed != 1 || !s1.Ended() {
		t.Fatal("the old session's work was not closed")
	}
	if _, _, err := s1.Resolve("x"); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("the old session's key still works: %v", err)
	}
}

func TestAnIdleSessionEnds(t *testing.T) {
	a, clock := newAuth(t)
	creds, s, _ := a.SetUp(adminPassword)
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
	if lookup() != nil || !s.Ended() || c.closed != 1 {
		t.Fatal("the session outlived its limit")
	}
	if _, _, err := s.Resolve("x"); !errors.Is(err, ErrKeyDropped) {
		t.Fatalf("the key outlived the session: %v", err)
	}
	// Something attached after the end is closed at once.
	late := &closer{}
	s.Attach(late)
	if late.closed != 1 {
		t.Fatal("work attached to an ended session was kept")
	}
}
