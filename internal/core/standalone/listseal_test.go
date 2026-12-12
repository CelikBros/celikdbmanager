package standalone

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// rewrite reads the store file, changes it, and writes it back, as anybody who
// can write the data folder (or put back a backup of it) can.
func rewrite(t *testing.T, dir string, change func(f *storeFile)) {
	t.Helper()
	path := filepath.Join(dir, StoreFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f storeFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	change(&f)
	out, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// unlockAgain opens the store in dir as the program does at start and unlocks
// it with the administrator password.
func unlockAgain(t *testing.T, dir string) (*Store, *DataKey, error) {
	t.Helper()
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	k, err := s.Unlock(adminPassword)
	return s, k, err
}

// Two connections' names swapped in the file showed the production server
// as "scratch copy". Every field of every connection is sealed with the list:
// the store does not open, and says it was changed outside the program.
func TestNamesAreBoundToTheirConnections(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, Draft{Name: "production", Driver: coretest.ID,
		Values: map[string]string{"host": "prod.example"}, Secrets: engine.Secrets{"password": engine.NewSecret("prod-secret-1")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, Draft{Name: "scratch copy", Driver: coretest.ID,
		Values: map[string]string{"host": "scratch.example"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := unlockAgain(t, dir); err != nil {
		t.Fatalf("the store as written: %v", err)
	}
	rewrite(t, dir, func(f *storeFile) {
		f.Connections[0].Name, f.Connections[1].Name = f.Connections[1].Name, f.Connections[0].Name
	})
	reopened, k, err := unlockAgain(t, dir)
	if !errors.Is(err, ErrStoreChanged) || k != nil {
		t.Fatalf("names swapped outside the program: %v", err)
	}
	if err.Error() != "the store of saved connections was changed outside the program" {
		t.Fatalf("the error says %q", err)
	}
	// Refused, not repaired: the file is left as it is.
	if names := reopened.Connections(); len(names) != 2 || names[0].Name != "production" || names[0].Values["host"] != "scratch.example" {
		t.Fatalf("the store was changed: %+v", names)
	}
}

// A connection deleted by the person and put back from an older copy of the
// file, one removed, two put in another order, a value or a secret changed:
// the list as a whole is sealed, so none of these opens.
func TestAConnectionPutBackOrRemovedOutsideTheProgramIsRefused(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Create(key, Draft{Name: "one", Driver: coretest.ID,
		Values: map[string]string{"host": "db.example"}, Secrets: engine.Secrets{"password": engine.NewSecret("old-leaked-pass")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, Draft{Name: "two", Driver: coretest.ID, Values: map[string]string{"host": "two.example"}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, StoreFile)
	var before storeFile
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &before); err != nil {
		t.Fatal(err)
	}
	// The person replaces the password, then deletes the connection.
	if _, err := s.Update(key, c.ID, c.Version, Draft{Name: "one", Driver: coretest.ID,
		Values: map[string]string{"host": "db.example"}, Secrets: engine.Secrets{"password": engine.NewSecret("new-pass")}},
		map[string]bool{"password": true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(key, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := unlockAgain(t, dir); err != nil {
		t.Fatalf("the store as written: %v", err)
	}
	now, _ := os.ReadFile(path)
	cases := map[string]func(f *storeFile){
		"the deleted connection put back": func(f *storeFile) {
			f.Connections = append([]storedConn{before.Connections[0]}, f.Connections...)
		},
		"a connection removed":    func(f *storeFile) { f.Connections = f.Connections[:0] },
		"the list's seal removed": func(f *storeFile) { f.List = nil },
		"the list's seal of the older copy": func(f *storeFile) {
			f.List = before.List
		},
		"a value changed": func(f *storeFile) { f.Connections[0].Values["host"] = "elsewhere.example" },
		"a connection added": func(f *storeFile) {
			f.Connections = append(f.Connections, storedConn{ID: "aa", Name: "new", Version: 1, Driver: coretest.ID,
				Values: map[string]string{}, Secrets: map[string]sealedValue{}})
		},
	}
	for name, change := range cases {
		if err := os.WriteFile(path, now, 0o600); err != nil {
			t.Fatal(err)
		}
		rewrite(t, dir, change)
		if _, _, err := unlockAgain(t, dir); !errors.Is(err, ErrStoreChanged) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Two connections in another order.
	s2, dir2 := newStore(t)
	k2, _ := s2.SetUp(adminPassword)
	for _, name := range []string{"a", "b"} {
		if _, err := s2.Create(k2, Draft{Name: name, Driver: coretest.ID, Values: map[string]string{}}); err != nil {
			t.Fatal(err)
		}
	}
	rewrite(t, dir2, func(f *storeFile) { f.Connections[0], f.Connections[1] = f.Connections[1], f.Connections[0] })
	if _, _, err := unlockAgain(t, dir2); !errors.Is(err, ErrStoreChanged) {
		t.Errorf("two connections in another order: %v", err)
	}
	// A secret's sealed text changed.
	s3, dir3 := newStore(t)
	k3, _ := s3.SetUp(adminPassword)
	if _, err := s3.Create(k3, Draft{Name: "a", Driver: coretest.ID, Values: map[string]string{},
		Secrets: engine.Secrets{"password": engine.NewSecret("a-secret")}}); err != nil {
		t.Fatal(err)
	}
	rewrite(t, dir3, func(f *storeFile) {
		v := f.Connections[0].Secrets["password"]
		v.Nonce = bytes.Repeat([]byte{1}, len(v.Nonce))
		f.Connections[0].Secrets["password"] = v
	})
	if _, _, err := unlockAgain(t, dir3); !errors.Is(err, ErrStoreChanged) {
		t.Errorf("a secret's nonce changed: %v", err)
	}
	// Its sealed text changed (the nonce as it was).
	s4, dir4 := newStore(t)
	k4, _ := s4.SetUp(adminPassword)
	if _, err := s4.Create(k4, Draft{Name: "a", Driver: coretest.ID, Values: map[string]string{},
		Secrets: engine.Secrets{"password": engine.NewSecret("a-secret")}}); err != nil {
		t.Fatal(err)
	}
	rewrite(t, dir4, func(f *storeFile) {
		v := f.Connections[0].Secrets["password"]
		v.Sealed = append([]byte(nil), v.Sealed...)
		v.Sealed[0] ^= 1
		f.Connections[0].Secrets["password"] = v
	})
	if _, _, err := unlockAgain(t, dir4); !errors.Is(err, ErrStoreChanged) {
		t.Errorf("a secret's sealed text changed: %v", err)
	}
}

// A wrong password says it is wrong, whatever was changed: the list is checked
// only with the data key open.
func TestAWrongPasswordIsToldBeforeAChangedStore(t *testing.T) {
	s, dir := newStore(t)
	key, _ := s.SetUp(adminPassword)
	if _, err := s.Create(key, Draft{Name: "a", Driver: coretest.ID, Values: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	rewrite(t, dir, func(f *storeFile) { f.Connections[0].Name = "b" })
	reopened, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Unlock("not the password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("a wrong password on a changed store: %v", err)
	}
}

// formatOneStore is a store as versions from before the first release wrote
// it (format 1, no list's seal), set up with adminPassword and the cheap
// parameters: a connection "production" with a password, and one "scratch
// copy" without one.
const formatOneStore = `{"format":1,"key":{"kdf":"argon2id","params":{"time":1,"memory_kib":64,"threads":1},` +
	`"salt":"VxUrnTVPHVRZIcEX9AoBEg==","nonce":"+Z95dfsaXqe4/B/AyvqB7nwC4NGA18YN",` +
	`"sealed":"FE+xdMvF0brPt6c3DdeTio4zFmdJuxp/8dGF4YAtgJJAD/GU5u5gPid8duHJfh1f"},"connections":[` +
	`{"id":"6299880f4f618b448e6a6101a2275fa1","name":"production","version":1,"driver":"stub",` +
	`"values":{"host":"prod.example","port":"5432","user":"app"},"secrets":{"password":` +
	`{"nonce":"M+AgfpB8Y7FUhPPxTj5jyuGDuBLaQkFr","sealed":"NLjknmvggfokWu2OjNec3UPM+cOiSTS4cPdfhoHtKngpPIg="}}},` +
	`{"id":"cbcbb769f9f81539323274650d51845a","name":"scratch copy","version":1,"driver":"stub",` +
	`"values":{"host":"scratch.example","port":"5432","user":"app"},"secrets":{}}]}`

// A store of format 1 was written only by versions from before the first
// release, and has no list's seal: taken over, an edited copy of it would be
// sealed as it was found. It is refused when the store is opened, before any
// password is asked, with words that say what it is and what to do, and the
// file is left byte for byte as it was.
func TestAStoreOfFormatOneIsRefusedAndLeftAsItIs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, StoreFile)
	if err := os.WriteFile(path, []byte(formatOneStore), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(dir, cheap)
	if !errors.Is(err, errBadStoreFormat) || s != nil {
		t.Fatalf("a store of format 1: %v", err)
	}
	for _, words := range []string{"from before the first release", "store format 1", "move the file out of " + dir,
		"the program deletes nothing"} {
		if !strings.Contains(err.Error(), words) {
			t.Errorf("the refusal does not say %q: %v", words, err)
		}
	}
	if now, _ := os.ReadFile(path); string(now) != formatOneStore {
		t.Fatal("the refused store was changed")
	}
	// Another format this version does not read names its number.
	other := strings.Replace(formatOneStore, `"format":1`, `"format":3`, 1)
	if err := os.WriteFile(path, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(dir, cheap); !errors.Is(err, errBadStoreFormat) ||
		!strings.Contains(err.Error(), "store format 3") || !strings.Contains(err.Error(), "the program deletes nothing") {
		t.Fatalf("a store of format 3: %v", err)
	}
}

// A store of the present format whose format is rewritten to 1 does not
// open either: the format alone decides, not whether a list's seal is there.
func TestAStoreRewrittenToFormatOneDoesNotOpen(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, Draft{Name: "a", Driver: coretest.ID, Values: map[string]string{},
		Secrets: engine.Secrets{"password": engine.NewSecret("a-secret")}}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(f *storeFile){
		"with its list's seal":    func(f *storeFile) { f.Format = 1 },
		"without its list's seal": func(f *storeFile) { f.Format = 1; f.List = nil },
	} {
		if _, _, err := unlockAgain(t, dir); err != nil {
			t.Fatalf("the store as written: %v", err)
		}
		path := filepath.Join(dir, StoreFile)
		was, _ := os.ReadFile(path)
		rewrite(t, dir, change)
		changed, _ := os.ReadFile(path)
		if _, err := OpenStore(dir, cheap); !errors.Is(err, errBadStoreFormat) {
			t.Errorf("%s: %v", name, err)
		}
		if now, _ := os.ReadFile(path); !bytes.Equal(now, changed) {
			t.Errorf("%s: the refused store was changed", name)
		}
		if err := os.WriteFile(path, was, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A secret that does not open is carried over by a password change as it is
// (it did not open before either): the person types it again, and the other
// secrets are sealed under the new key. The store on disk opens only secrets
// whose list's seal held, so the secret is spoiled in the program's memory.
func TestAnUnopenableSecretIsCarriedOverByAPasswordChange(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	spoiled, err := s.Create(key, Draft{Name: "spoiled", Driver: coretest.ID, Values: map[string]string{},
		Secrets: engine.Secrets{"password": engine.NewSecret("spoiled-secret")}})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := s.Create(key, Draft{Name: "kept", Driver: coretest.ID, Values: map[string]string{},
		Secrets: engine.Secrets{"password": engine.NewSecret("kept-secret")}})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	v := s.file.Connections[0].Secrets["password"]
	v.Sealed = append([]byte(nil), v.Sealed...)
	v.Sealed[0] ^= 1
	s.file.Connections[0].Secrets["password"] = v
	s.mu.Unlock()
	if err := s.ChangePassword(key, "another password 7"); err != nil {
		t.Fatalf("the password change: %v", err)
	}
	reopened, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := reopened.Unlock("another password 7")
	if err != nil {
		t.Fatalf("after the change: %v", err)
	}
	if _, _, _, err := reopened.OpenConnection(k2, spoiled.ID); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a secret that did not open: %v", err)
	}
	if conn, _ := reopened.Connection(spoiled.ID); len(conn.SecretsSet) != 1 {
		t.Fatalf("the secret was dropped: %+v", conn)
	}
	if _, _, secrets, err := reopened.OpenConnection(k2, kept.ID); err != nil || secrets["password"].Reveal() != "kept-secret" {
		t.Fatalf("the other secret: %v", err)
	}
}
