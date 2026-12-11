package standalone

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// heldHeap is the heap in use after two collections.
func heldHeap() int64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

// shapedConn makes connection i of a store of one shape: values or secrets,
// each map with the given number of entries of short keys and empty values
// (the most memory for the least file), or with no maps at all.
func shapedConn(values, secrets int, sealed bool) func(i int) storedConn {
	return func(i int) storedConn {
		c := storedConn{ID: fmt.Sprintf("%032x", i), Version: 1, Driver: "stub"}
		if values >= 0 {
			c.Values = map[string]string{}
			for k := range values {
				c.Values[fmt.Sprint(k)] = ""
			}
		}
		if secrets >= 0 {
			c.Secrets = map[string]sealedValue{}
			for k := range secrets {
				v := sealedValue{}
				if sealed {
					v = sealedValue{Nonce: make([]byte, 24), Sealed: make([]byte, 16+8)}
				}
				c.Secrets[fmt.Sprint(k)] = v
			}
		}
		return c
	}
}

// What a store's connections cost bounds the memory they take: the store's own
// copy, and the copy a list of them makes, each measured after a collection, for
// the shapes that take the most memory for their cost (maps just past a size at
// which they grow, small maps that hold a whole group, connections with no
// values at all). Counting no memory for a map's entries, or for a connection
// itself, fails here (the eighth review: one connection of 1.15 million empty
// values cost 16.1 MB and held 89 MiB).
func TestAStoresMemoryIsBoundedByItsCost(t *testing.T) {
	for _, c := range []struct {
		name string
		n    int
		conn func(i int) storedConn
	}{
		{"no maps", 20000, shapedConn(-1, -1, false)},
		{"empty maps", 20000, shapedConn(0, 0, false)},
		{"one value", 5000, shapedConn(1, 0, false)},
		{"nine values", 5000, shapedConn(9, 0, false)},
		{"57 values", 1000, shapedConn(57, -1, false)},
		{"64 values", 1000, shapedConn(MaxFields, -1, false)},
		{"one secret", 5000, shapedConn(-1, 1, true)},
		{"29 secrets", 2000, shapedConn(-1, 29, false)},
		{"57 secrets", 800, shapedConn(-1, 57, false)},
		{"64 secrets", 600, shapedConn(-1, MaxFields, true)},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStoreAs(t, dir, c.n, c.conn, false)
			before := heldHeap()
			s, err := OpenStore(dir, cheap)
			if err != nil {
				t.Fatal(err)
			}
			store := heldHeap() - before
			list := s.Connections()
			listed := heldHeap() - before - store
			cost := int64(s.cost - baseCost)
			runtime.KeepAlive(list)
			runtime.KeepAlive(s)
			t.Logf("cost %d; the store holds %d (%.2f), a list %d (%.2f)", cost, store, float64(store)/float64(cost),
				listed, float64(listed)/float64(cost))
			if store > cost || listed > cost {
				t.Fatalf("the connections cost %d bytes, and hold %d in the store and %d in a list", cost, store, listed)
			}
			if store < cost/4 {
				t.Fatalf("the store holds %d bytes against %d counted: the measurement is not what the test means", store, cost)
			}
		})
	}
}

// The store file as this program writes it is never longer than what its
// connections cost, whatever their texts hold: quotes, control characters,
// U+2028 and "<" are written escaped in the file as recordCost counts them, and
// text outside ASCII as its UTF-8 bytes in both. So a save that the cost lets
// through never writes a file the next start refuses for its size.
func TestTheFileAsWrittenIsNeverLongerThanTheCost(t *testing.T) {
	for _, value := range []string{
		"",
		strings.Repeat("h", MaxValueBytes),
		strings.Repeat(`"`, MaxValueBytes),
		strings.Repeat("\x01", MaxValueBytes),
		strings.Repeat(" ", MaxValueBytes/3),
		strings.Repeat("<", MaxValueBytes),
		strings.Repeat("é", MaxValueBytes/2),
	} {
		s, dir := newStore(t)
		key, err := s.SetUp(adminPassword)
		if err != nil {
			t.Fatal(err)
		}
		check := func(when string) {
			t.Helper()
			info, err := os.Stat(filepath.Join(dir, StoreFile))
			if err != nil {
				t.Fatal(err)
			}
			if info.Size() > int64(s.cost) {
				t.Fatalf("%q, %s: the file is %d bytes, the cost %d", value[:min(len(value), 3)], when, info.Size(), s.cost)
			}
		}
		check("set up")
		var last Connection
		for i := range 3 {
			d := Draft{Name: value, Driver: "stub", Values: map[string]string{"host": value, "user": value},
				Secrets: engine.Secrets{"password": engine.NewSecret(value + "p")}}
			if last, err = s.Create(key, d); err != nil {
				t.Fatal(err)
			}
			check(fmt.Sprintf("connection %d", i+1))
		}
		if _, err := s.Update(key, last.ID, last.Version, Draft{Name: "x", Driver: "stub", Values: map[string]string{"host": value}},
			map[string]bool{"password": true}); err != nil {
			t.Fatal(err)
		}
		check("an edit")
		if err := s.Delete(key, last.ID); err != nil {
			t.Fatal(err)
		}
		check("a deletion")
	}
	// The file's fixed part, with the largest parameters a key may have,
	// fits in baseCost with the list answer's brackets.
	f := storeFile{Format: FormatVersion, Key: &wrappedKey{KDF: "argon2id", Params: KDF{Time: 16, MemoryKiB: 1024 * 1024, Threads: 255},
		Salt: make([]byte, saltSize), Nonce: make([]byte, 24), Sealed: make([]byte, keySize+16)}, Connections: []storedConn{}}
	data, _ := json.Marshal(f)
	if len(data)+3 > baseCost {
		t.Fatalf("the file's fixed part is %d bytes", len(data))
	}
}

// A store file longer than MaxStoreBytes is never written, whatever the cost
// says: the save is refused with ErrStoreFull and the file is left as it is,
// with no temporary file beside it; a file of exactly the bound is written. (The
// eighth review's scenario: a store from an older version, cost 16,776,944 and
// file 16,777,179 bytes as the cost was then counted; renaming its small
// connection by 250 bytes passed the cost and, without this rule, wrote a file
// the next start refused. The cost now counts more than the file, see
// TestTheFileAsWrittenIsNeverLongerThanTheCost, so this rule is the one that
// decides should the two drift apart again.)
func TestNoFileLargerThanTheBoundIsWritten(t *testing.T) {
	dir := t.TempDir()
	writeStoreAs(t, dir, 1, plainConn, false)
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	with := func(host string) storeFile {
		big := plainConn(1)
		big.Values["host"] = host
		f := s.file
		f.Connections = append(append([]storedConn(nil), s.file.Connections...), big)
		return f
	}
	empty, _ := json.Marshal(with(""))
	before := fileHash(t, dir)
	if err := s.write(with(strings.Repeat("h", MaxStoreBytes+1-len(empty)))); !errors.Is(err, ErrStoreFull) {
		t.Fatalf("a file one byte past the bound: %v", err)
	}
	if fileHash(t, dir) != before {
		t.Fatal("the refused file was written")
	}
	if names, _ := filepath.Glob(filepath.Join(dir, ".store-*")); len(names) != 0 {
		t.Fatalf("left behind: %v", names)
	}
	if err := s.write(with(strings.Repeat("h", MaxStoreBytes-len(empty)))); err != nil {
		t.Fatalf("a file of exactly the bound: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dir, StoreFile)); err != nil || info.Size() != MaxStoreBytes {
		t.Fatalf("written: %v %v", info, err)
	}
}

// The review's scenario as the store is counted now: an older version's store
// of three large connections and a small one, a few hundred bytes short of the
// bound; renaming the small one by 250 bytes is refused, the file is left as
// it is and the store still opens. A rename that fits is taken, and the file
// it writes opens.
func TestARenameNearTheBoundNeverShutsThePersonOut(t *testing.T) {
	for _, c := range []struct {
		name string
		room int
		ok   bool
	}{{"past the bound", 200, false}, {"within it", 400, true}} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			nearlyFull(t, dir, c.room, strings.Repeat("h", 3600<<10))
			s, err := OpenStore(dir, cheap)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(s.file.Connections); n != 5 {
				t.Fatalf("%d connections", n)
			}
			key, err := s.Unlock(adminPassword)
			if err != nil {
				t.Fatal(err)
			}
			small := plainConn(0)
			before := fileHash(t, dir)
			_, err = s.Update(key, small.ID, 1, Draft{Name: small.Name + strings.Repeat("n", 250), Driver: "stub",
				Values: small.Values}, nil)
			switch {
			case c.ok && err != nil:
				t.Fatalf("a rename that fits: %v", err)
			case !c.ok && !errors.Is(err, ErrStoreFull):
				t.Fatalf("a rename past the bound: %v", err)
			case !c.ok && fileHash(t, dir) != before:
				t.Fatal("the refused rename changed the file")
			}
			if _, err := OpenStore(dir, cheap); err != nil {
				t.Fatalf("the store no longer opens: %v", err)
			}
			sameCost(t, s, dir)
		})
	}
}

// A connection holds at most MaxFields values and secrets together: a new one
// or an edit past it is refused, changing nothing; at it, taken.
func TestAConnectionHoldsAtMostMaxFieldsValues(t *testing.T) {
	s, _ := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	draftOf := func(values, secrets int) Draft {
		d := Draft{Name: "main", Driver: "stub", Values: map[string]string{}, Secrets: engine.Secrets{}}
		for i := range values {
			d.Values[fmt.Sprintf("v%d", i)] = "x"
		}
		for i := range secrets {
			d.Secrets[fmt.Sprintf("s%d", i)] = engine.NewSecret("p")
		}
		return d
	}
	ok, err := s.Create(key, draftOf(MaxFields-1, 1))
	if err != nil {
		t.Fatalf("at the bound: %v", err)
	}
	for _, d := range []Draft{draftOf(MaxFields+1, 0), draftOf(MaxFields, 1), draftOf(0, MaxFields+1)} {
		if _, err := s.Create(key, d); !errors.Is(err, ErrTooManyFields) {
			t.Fatalf("a new connection of %d values and %d secrets: %v", len(d.Values), len(d.Secrets), err)
		}
		if _, err := s.Update(key, ok.ID, ok.Version, d, nil); !errors.Is(err, ErrTooManyFields) {
			t.Fatalf("an edit of %d values and %d secrets: %v", len(d.Values), len(d.Secrets), err)
		}
	}
	if n := len(s.Connections()); n != 1 {
		t.Fatalf("%d connections", n)
	}
}

// A store with a connection of more than MaxFields values and secrets is
// refused at start, as a store too large is: a plain message that names the
// file, the cause and the bound, and the file left as it is. Among them the
// review's: one connection of very many empty values, within every other bound.
func TestAStoreWithAConnectionOfTooManyValuesIsRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		conn func(i int) storedConn
	}{
		{"one past the bound", shapedConn(MaxFields-4, 5, false)},
		{"very many", shapedConn(200000, -1, false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeStoreAs(t, dir, 1, c.conn, false)
			before := fileHash(t, dir)
			_, err := OpenStore(dir, cheap)
			if !errors.Is(err, ErrTooManyFields) {
				t.Fatalf("opened: %v", err)
			}
			if msg := err.Error(); !strings.Contains(msg, filepath.Join(dir, StoreFile)) || !strings.Contains(msg, "more than 64") ||
				!strings.Contains(msg, "left as it is") {
				t.Fatalf("the message: %s", msg)
			}
			if fileHash(t, dir) != before {
				t.Fatal("the refused file was changed")
			}
		})
	}
	// At the bound, it opens.
	dir := t.TempDir()
	writeStoreAs(t, dir, 1, shapedConn(MaxFields-5, 5, false), false)
	if _, err := OpenStore(dir, cheap); err != nil {
		t.Fatalf("a connection at the bound: %v", err)
	}
}

// A connection stored by an older version with a password longer than
// MaxSecretBytes still opens and is deleted; a rename that would keep the
// password is refused naming the password's field, the bound, and that it is
// the stored one (not "the connection is too long", as before: the eighth
// review); a rename with the password typed again, within the bound, is taken.
func TestAStoredSecretPastItsBoundIsNamedAndTypedAgain(t *testing.T) {
	for _, length := range []int{MaxSecretBytes + 1, 60000} {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			dir := t.TempDir()
			writeStoreAs(t, dir, 0, nil, false)
			s, err := OpenStore(dir, cheap)
			if err != nil {
				t.Fatal(err)
			}
			key, err := s.Unlock(adminPassword)
			if err != nil {
				t.Fatal(err)
			}
			long := strings.Repeat("p", length)
			olds := make([]storedConn, 2)
			for i := range olds {
				c := plainConn(i)
				c.Secrets = map[string]sealedValue{}
				_ = key.use(func(k []byte) error {
					nonce, sealed := seal(k, []byte(long), secretAD(c.ID, "password", c.Driver, c.Values))
					c.Secrets["password"] = sealedValue{Nonce: nonce, Sealed: sealed}
					return nil
				})
				olds[i] = c
			}
			old := olds[0]
			writeStoreAs(t, dir, 2, func(i int) storedConn { return olds[i] }, false)
			if s, err = OpenStore(dir, cheap); err != nil {
				t.Fatal(err)
			}
			// The other one, its password as stored, is deleted.
			if err := s.Delete(key, olds[1].ID); err != nil {
				t.Fatal(err)
			}
			// It opens: the stored password is read whole.
			_, _, secrets, err := s.OpenConnection(key, old.ID)
			if err != nil || secrets["password"].Reveal() != long {
				t.Fatalf("opened: %d bytes, %v", len(secrets["password"].Reveal()), err)
			}
			rename := Draft{Name: "renamed", Driver: "stub", Values: old.Values}
			_, err = s.Update(key, old.ID, 1, rename, map[string]bool{"password": true})
			var tl *TooLongError
			if !errors.As(err, &tl) || tl.Field != "password" || tl.Limit != MaxSecretBytes || !tl.Stored {
				t.Fatalf("renamed, the password kept: %#v", err)
			}
			if strings.Contains(err.Error(), long[:100]) {
				t.Fatal("the error repeats the password")
			}
			rename.Secrets = engine.Secrets{"password": engine.NewSecret("typed again")}
			c, err := s.Update(key, old.ID, 1, rename, map[string]bool{"password": true})
			if err != nil || c.Name != "renamed" {
				t.Fatalf("renamed, the password typed again: %v", err)
			}
			if err := s.Delete(key, old.ID); err != nil {
				t.Fatal(err)
			}
			sameCost(t, s, dir)
		})
	}
}
