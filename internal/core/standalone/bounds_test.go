package standalone

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

func draft(host, password string) Draft {
	d := Draft{Name: "main", Driver: "stub", Values: map[string]string{"host": host, "user": "app"}}
	if password != "" {
		d.Secrets = engine.Secrets{"password": engine.NewSecret(password)}
	}
	return d
}

// tooLong reports the field and the bound of a TooLongError, or fails.
func tooLong(t *testing.T, err error) (string, int) {
	t.Helper()
	var long *TooLongError
	if !errors.As(err, &long) {
		t.Fatalf("not refused as too long: %v", err)
	}
	return long.Field, long.Limit
}

// Each value and each secret of a connection is held to its bound, at a new
// connection and at an edit; a value at its bound is taken. The refusal names
// the field and the bound, never the value.
func TestEveryValueIsHeldToItsBound(t *testing.T) {
	s, _ := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := s.Create(key, draft(strings.Repeat("h", MaxValueBytes), strings.Repeat("p", MaxSecretBytes)))
	if err != nil {
		t.Fatalf("values at their bounds: %v", err)
	}
	for _, c := range []struct {
		name  string
		d     Draft
		field string
		limit int
	}{
		{"a host", draft(strings.Repeat("h", MaxValueBytes+1), ""), "host", MaxValueBytes},
		{"a password", draft("h", strings.Repeat("p", MaxSecretBytes+1)), "password", MaxSecretBytes},
		{"a name", Draft{Name: strings.Repeat("n", MaxValueBytes+1), Driver: "stub"}, "name", MaxValueBytes},
	} {
		_, err := s.Create(key, c.d)
		if f, l := tooLong(t, err); f != c.field || l != c.limit {
			t.Fatalf("%s: field %q, bound %d", c.name, f, l)
		}
		if strings.Contains(err.Error(), strings.Repeat("h", 100)) || strings.Contains(err.Error(), strings.Repeat("p", 100)) {
			t.Fatalf("%s: the error repeats the value: %v", c.name, err)
		}
		_, err = s.Update(key, ok.ID, ok.Version, c.d, map[string]bool{"password": true})
		if f, l := tooLong(t, err); f != c.field || l != c.limit {
			t.Fatalf("%s, at an edit: field %q, bound %d", c.name, f, l)
		}
	}
	if n := len(s.Connections()); n != 1 {
		t.Fatalf("%d connections saved", n)
	}
}

// A connection whose values each pass, and which as stored passes
// MaxRecordBytes, is refused as a whole, with no field.
func TestAConnectionIsHeldToItsBoundAsAWhole(t *testing.T) {
	s, _ := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	d := Draft{Name: "main", Driver: "stub", Values: map[string]string{}}
	// Each "<" is written as six bytes: 6 KiB a value, eleven of them.
	for i := range 11 {
		d.Values[fmt.Sprintf("v%d", i)] = strings.Repeat("<", MaxValueBytes)
	}
	_, err = s.Create(key, d)
	if f, l := tooLong(t, err); f != "" || l != MaxRecordBytes {
		t.Fatalf("field %q, bound %d", f, l)
	}
	delete(d.Values, "v10")
	if _, err := s.Create(key, d); err != nil {
		t.Fatalf("ten such values: %v", err)
	}
}

// writeStore writes a store file by hand: the key of a store set up with
// adminPassword, and n connections made by conn, the list sealed with the
// store's data key as the program seals it (the stores these tests make stand
// for ones an older version wrote past today's bounds, not for ones changed
// outside the program).
func writeStore(t *testing.T, dir string, n int, conn func(i int) storedConn) {
	t.Helper()
	writeStoreAs(t, dir, n, conn, true)
}

// writeStoreAs is writeStore, with the indentation older versions wrote or
// without it, as the program writes now.
func writeStoreAs(t *testing.T, dir string, n int, conn func(i int) storedConn, indent bool) {
	t.Helper()
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	var key *DataKey
	if s.IsSetUp() {
		key, err = s.Unlock(adminPassword)
	} else {
		key, err = s.SetUp(adminPassword)
	}
	if err != nil {
		t.Fatal(err)
	}
	f := s.file
	f.Connections = nil
	for i := range n {
		f.Connections = append(f.Connections, conn(i))
	}
	_ = key.use(func(k []byte) error { f.List = sealList(k, f); return nil })
	data, err := json.Marshal(f)
	if indent {
		data, err = json.MarshalIndent(f, "", "\t")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, StoreFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func plainConn(i int) storedConn {
	return storedConn{ID: fmt.Sprintf("%032x", i), Name: fmt.Sprintf("c%04d", i), Version: 1, Driver: "stub",
		Values: map[string]string{"host": "h", "user": "u"}}
}

// A store holds at most MaxSaved connections: the next is refused, changing
// nothing, and once one is deleted another is saved.
func TestTheStoreHoldsAtMostMaxSavedConnections(t *testing.T) {
	dir := t.TempDir()
	writeStore(t, dir, MaxSaved, plainConn)
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.Unlock(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, draft("h", "")); !errors.Is(err, ErrTooManySaved) {
		t.Fatalf("connection %d: %v", MaxSaved+1, err)
	}
	if n := len(s.Connections()); n != MaxSaved {
		t.Fatalf("%d connections", n)
	}
	if err := s.Delete(key, plainConn(0).ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, draft("h", "")); err != nil {
		t.Fatalf("after a deletion: %v", err)
	}
	sameCost(t, s, dir)
}

// A store written past the bounds (by an older version) opens and loses
// nothing: every connection can be read, the over-long one edited down and
// deleted; it cannot be saved again as it is, and no new connection passes
// while the store holds too many.
func TestAStorePastTheBoundsOpensAndLosesNothing(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("h", 4*MaxValueBytes)
	writeStore(t, dir, MaxSaved+5, func(i int) storedConn {
		c := plainConn(i)
		if i == 0 {
			c.Values["host"] = long
		}
		return c
	})
	before := fileHash(t, dir)
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatalf("a store past the bounds does not open: %v", err)
	}
	if fileHash(t, dir) != before {
		t.Fatal("opening changed the store file")
	}
	key, err := s.Unlock(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(s.Connections()); n != MaxSaved+5 {
		t.Fatalf("%d connections read", n)
	}
	over, err := s.Connection(plainConn(0).ID)
	if err != nil || over.Values["host"] != long {
		t.Fatalf("the over-long connection reads %d bytes of host: %v", len(over.Values["host"]), err)
	}
	// Saved again as it is: refused.
	again := Draft{Name: over.Name, Driver: over.Driver, Values: over.Values}
	if f, _ := tooLong(t, func() error { _, err := s.Update(key, over.ID, over.Version, again, nil); return err }()); f != "host" {
		t.Fatalf("saved again as it is: field %q", f)
	}
	// Edited down: taken.
	down := Draft{Name: over.Name, Driver: over.Driver, Values: map[string]string{"host": "h", "user": "u"}}
	if _, err := s.Update(key, over.ID, over.Version, down, nil); err != nil {
		t.Fatalf("edited down: %v", err)
	}
	if _, err := s.Create(key, draft("h", "")); !errors.Is(err, ErrTooManySaved) {
		t.Fatalf("a new connection in a store that holds too many: %v", err)
	}
	if err := s.Delete(key, over.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(s.Connections()); n != MaxSaved+4 {
		t.Fatalf("%d connections after a deletion", n)
	}
	sameCost(t, s, dir)
}

// sameCost checks the store's running count (see recordCost) against the
// count made afresh from its connections and against the file reopened.
func sameCost(t *testing.T, s *Store, dir string) {
	t.Helper()
	want := baseCost
	for _, c := range s.file.Connections {
		n, _ := recordCost(c)
		want += n
	}
	if s.cost != want {
		t.Fatalf("the store counts %d, its connections %d", s.cost, want)
	}
	again, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if again.cost != want {
		t.Fatalf("the store counts %d, reopened %d", s.cost, again.cost)
	}
}

func fileHash(t *testing.T, dir string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(data)
}

// A store file larger than OpenStore reads is refused with a plain message that
// names the file and the bound, and is left as it is; so is one that is smaller
// on disk but whose connections, as this program writes them, pass the bound
// (a file written by hand without the escaping).
func TestAStoreFileTooLargeIsRefusedAndLeftAsItIs(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(t *testing.T, dir string)
	}{
		{"larger on disk", func(t *testing.T, dir string) {
			writeStore(t, dir, 1, plainConn)
			data, _ := os.ReadFile(filepath.Join(dir, StoreFile))
			// JSON allows any whitespace after the value.
			padded := append(data, []byte(strings.Repeat(" ", MaxStoreBytes+1-len(data)))...)
			if err := os.WriteFile(filepath.Join(dir, StoreFile), padded, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"larger as written", func(t *testing.T, dir string) {
			writeStore(t, dir, 1, plainConn)
			data, _ := os.ReadFile(filepath.Join(dir, StoreFile))
			// 3 MiB of "<" in a value, written raw: 18 MiB as this
			// program writes it.
			raw := strings.Replace(string(data), `"host": "h"`, `"host": "`+strings.Repeat("<", 3<<20)+`"`, 1)
			if err := os.WriteFile(filepath.Join(dir, StoreFile), []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.make(t, dir)
			before := fileHash(t, dir)
			_, err := OpenStore(dir, cheap)
			if !errors.Is(err, ErrStoreTooLarge) {
				t.Fatalf("opened: %v", err)
			}
			if msg := err.Error(); !strings.Contains(msg, filepath.Join(dir, StoreFile)) || !strings.Contains(msg, "16 MiB") ||
				!strings.Contains(msg, "left as it is") {
				t.Fatalf("the message: %s", msg)
			}
			if fileHash(t, dir) != before {
				t.Fatal("the refused file was changed")
			}
		})
	}
}

// nearlyFull writes, as the program writes it, a store made past the bounds
// (connections with the host given, more of them than MaxSaved or each longer
// than MaxRecordBytes) whose connections count exactly room bytes less than
// MaxStoreBytes. Connection 0 is a small one.
func nearlyFull(t *testing.T, dir string, room int, host string) {
	t.Helper()
	big := plainConn(1)
	big.Values["host"] = host
	per, _ := recordCost(big)
	small, _ := recordCost(plainConn(0))
	filler := plainConn(2)
	filler.Values["host"] = ""
	base, _ := recordCost(filler)
	left := MaxStoreBytes - baseCost - room - small
	n := left/per - 1
	pad := left - n*per - base
	writeStoreAs(t, dir, n+2, func(i int) storedConn {
		switch {
		case i == 0:
			return plainConn(0)
		case i == n+1:
			c := plainConn(i)
			c.Values["host"] = strings.Repeat("h", pad)
			return c
		}
		c := plainConn(i)
		c.Values["host"] = big.Values["host"]
		return c
	}, false)
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if got := MaxStoreBytes - s.cost; got != room {
		t.Fatalf("the store has %d bytes of room, not %d", got, room)
	}
}

// In a store that already holds nearly MaxStoreBytes (made past the other
// bounds), a new connection or an edit that would pass it is refused, changing
// nothing, and one that fits exactly is taken; the store stays one that opens.
func TestASaveThatWouldPassTheStoreBoundIsRefused(t *testing.T) {
	grow := Draft{Name: "c0", Driver: "stub", Values: map[string]string{"host": strings.Repeat("h", 1000), "user": "u"}}
	cost := func(d Draft) int {
		c, _ := recordCost(storedConn{ID: plainConn(0).ID, Name: d.Name, Version: 2, Driver: d.Driver, Values: d.Values,
			Secrets: map[string]sealedValue{}})
		return c
	}
	small, _ := recordCost(plainConn(0))
	growth := cost(grow) - small
	for _, c := range []struct {
		name string
		room int
		ok   bool
	}{{"one byte short", growth - 1, false}, {"exactly", growth, true}} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			nearlyFull(t, dir, c.room, strings.Repeat("<", 5<<10)) // 30 KiB as written
			s, err := OpenStore(dir, cheap)
			if err != nil {
				t.Fatal(err)
			}
			key, err := s.Unlock(adminPassword)
			if err != nil {
				t.Fatal(err)
			}
			before := fileHash(t, dir)
			_, err = s.Update(key, plainConn(0).ID, 1, grow, nil)
			if c.ok {
				if err != nil {
					t.Fatalf("an edit that fits exactly: %v", err)
				}
			} else {
				if !errors.Is(err, ErrStoreFull) {
					t.Fatalf("an edit past the store's bound: %v", err)
				}
				if fileHash(t, dir) != before {
					t.Fatal("the refused edit changed the store file")
				}
			}
			if _, err := OpenStore(dir, cheap); err != nil {
				t.Fatalf("the store no longer opens: %v", err)
			}
			sameCost(t, s, dir)
		})
	}
}

// The same for a new connection, in a store of fewer than MaxSaved
// connections, each past MaxRecordBytes. The file, written without
// indentation, is shorter than what they count (see
// TestTheFileAsWrittenIsNeverLongerThanTheCost), so the count refuses, not the
// rule on the file's size.
func TestANewConnectionThatWouldPassTheStoreBoundIsRefused(t *testing.T) {
	d := draft(strings.Repeat("h", 1000), "")
	dir := t.TempDir()
	nearlyFull(t, dir, 2500, strings.Repeat("h", 160<<10))
	s, err := OpenStore(dir, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(s.Connections()); n >= MaxSaved {
		t.Fatalf("%d connections: the number would refuse first", n)
	}
	key, err := s.Unlock(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	before := fileHash(t, dir)
	if _, err := s.Create(key, d); !errors.Is(err, ErrStoreFull) {
		t.Fatalf("a new connection past the store's bound: %v", err)
	}
	if fileHash(t, dir) != before {
		t.Fatal("the refused connection changed the store file")
	}
	if _, err := s.Create(key, draft("h", "")); err != nil {
		t.Fatalf("a small one that fits: %v", err)
	}
	if _, err := OpenStore(dir, cheap); err != nil {
		t.Fatalf("the store no longer opens: %v", err)
	}
	sameCost(t, s, dir)
	// A deletion makes room: the one refused before is taken now.
	if err := s.Delete(key, plainConn(1).ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, d); err != nil {
		t.Fatalf("after a deletion: %v", err)
	}
	sameCost(t, s, dir)
}
