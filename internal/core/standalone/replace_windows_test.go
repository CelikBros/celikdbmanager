//go:build windows

package standalone

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
)

// The store's replace is written through on Windows (MOVEFILE_WRITE_THROUGH
// beside MOVEFILE_REPLACE_EXISTING), and replaces a file that exists.
func TestTheStoresReplaceIsWrittenThrough(t *testing.T) {
	if replaceFlags != 0x1|0x8 {
		t.Fatalf("the replace passes the flags %#x, want MOVEFILE_REPLACE_EXISTING and MOVEFILE_WRITE_THROUGH", replaceFlags)
	}
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "old")
	if err := os.WriteFile(from, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(from, to); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(to); err != nil || string(data) != "new" {
		t.Fatalf("replaced: %q %v", data, err)
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Fatalf("the new file is still there: %v", err)
	}
	if err := replaceFile(filepath.Join(dir, "missing"), to); err == nil {
		t.Fatal("a missing file replaced the store")
	}
}

// waited is the time replaceFile waits in all before it gives up.
func waited() time.Duration {
	var all time.Duration
	for _, w := range replaceWaits {
		all += w
	}
	return all
}

// The waits are a few tries in a second or two at most.
func TestTheReplacesWaitsAreBounded(t *testing.T) {
	if all := waited(); all < time.Second || all > 2*time.Second || len(replaceWaits) < 3 || len(replaceWaits) > 10 {
		t.Fatalf("%d waits of %v in all", len(replaceWaits), all)
	}
}

// storeWithAConnection sets a store up with one connection.
func storeWithAConnection(t *testing.T) (*Store, *DataKey, string) {
	t.Helper()
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(key, Draft{Name: "first", Driver: coretest.ID, Values: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	return s, key, dir
}

// holdOpen opens the store file as another program reading it does (without
// letting others delete it), and returns the close.
func holdOpen(t *testing.T, dir string) func() {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	release := func() {
		if !closed {
			closed = true
			_ = f.Close()
		}
	}
	t.Cleanup(release)
	return release
}

// A store file that another program holds open for a moment (a backup, an
// indexing or a scanning program reading it) does not fail the save: the
// replace is tried again, and goes through once the file is let go.
func TestASaveWaitsForAFileHeldOpenForAMoment(t *testing.T) {
	s, key, dir := storeWithAConnection(t)
	release := holdOpen(t, dir)
	go func() {
		time.Sleep(200 * time.Millisecond)
		release()
	}()
	if _, err := s.Create(key, Draft{Name: "second", Driver: coretest.ID, Values: map[string]string{}}); err != nil {
		t.Fatalf("a save while the file was held for a moment: %v", err)
	}
	reopened, _, err := unlockAgain(t, dir)
	if err != nil || len(reopened.Connections()) != 2 {
		t.Fatalf("the store on disk: %v %+v", err, reopened)
	}
}

// A store file held open longer than the waits fails the save, after them
// and not much later, with the system's error; the temporary file is removed,
// and the store in memory and on disk stay as they were and agree. The same
// save goes through once the file is let go.
func TestASaveFailsForAFileHeldOpenPastTheWaits(t *testing.T) {
	s, key, dir := storeWithAConnection(t)
	path := filepath.Join(dir, StoreFile)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	release := holdOpen(t, dir)
	start := time.Now()
	_, err = s.Create(key, Draft{Name: "second", Driver: coretest.ID, Values: map[string]string{}})
	took := time.Since(start)
	if !errors.Is(err, errorAccessDenied) && !errors.Is(err, errorSharingViolation) {
		t.Fatalf("a save while the file was held: %v", err)
	}
	if took < waited() || took > waited()+time.Second {
		t.Fatalf("the save failed after %v; the waits are %v", took, waited())
	}
	release()
	if now, _ := os.ReadFile(path); !bytes.Equal(now, before) {
		t.Fatal("the store on disk was changed")
	}
	if names, _ := filepath.Glob(filepath.Join(dir, ".store-*")); len(names) != 0 {
		t.Fatalf("left behind: %v", names)
	}
	if c := s.Connections(); len(c) != 1 || c[0].Name != "first" {
		t.Fatalf("the store in memory: %+v", c)
	}
	if reopened, _, err := unlockAgain(t, dir); err != nil || len(reopened.Connections()) != 1 {
		t.Fatalf("the store on disk: %v", err)
	}
	if _, err := s.Create(key, Draft{Name: "second", Driver: coretest.ID, Values: map[string]string{}}); err != nil {
		t.Fatalf("the save once the file was let go: %v", err)
	}
}

// Only the two errors of another program's handle are tried again: a replace
// that fails otherwise (here, its new file is missing) fails at once.
func TestOtherReplaceErrorsAreNotTriedAgain(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "old")
	if err := os.WriteFile(to, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := replaceFile(filepath.Join(dir, "missing"), to)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing file: %v", err)
	}
	if took := time.Since(start); took >= replaceWaits[0] {
		t.Fatalf("a missing file was tried again: %v", took)
	}
}

// The store's new file, held open for a moment by another program as it is
// made (a scanning program reads a new file at once), does not fail the save
// either: the replace answers a sharing violation, and is tried again.
func TestASaveWaitsForItsNewFileHeldOpenForAMoment(t *testing.T) {
	s, key, dir := storeWithAConnection(t)
	var seen error
	writeStep = func(step string) error {
		if step != "replace" {
			return nil
		}
		names, _ := filepath.Glob(filepath.Join(dir, ".store-*.tmp"))
		if len(names) != 1 {
			return errors.New("no new file")
		}
		f, err := os.Open(names[0])
		if err != nil {
			return err
		}
		// What the replace answers while it is held.
		seen = moveFile(names[0], filepath.Join(dir, StoreFile))
		go func() {
			time.Sleep(200 * time.Millisecond)
			f.Close()
		}()
		return nil
	}
	_, err := s.Create(key, Draft{Name: "second", Driver: coretest.ID, Values: map[string]string{}})
	writeStep = nil
	if !errors.Is(seen, errorSharingViolation) {
		t.Fatalf("the replace answered %v while the new file was held", seen)
	}
	if err != nil {
		t.Fatalf("a save while its new file was held for a moment: %v", err)
	}
	if reopened, _, err := unlockAgain(t, dir); err != nil || len(reopened.Connections()) != 2 {
		t.Fatalf("the store on disk: %v", err)
	}
}

// The new file held open past the waits (a scanning program slower than the
// waits): the save fails, the new file is removed with the same waits, and
// one still held then is removed when the store is next opened; the store
// file is the one from before.
func TestANewFileHeldPastTheWaitsIsRemovedAtTheNextOpen(t *testing.T) {
	s, key, dir := storeWithAConnection(t)
	before, _ := os.ReadFile(filepath.Join(dir, StoreFile))
	var held *os.File
	writeStep = func(step string) error {
		if step != "replace" {
			return nil
		}
		names, _ := filepath.Glob(filepath.Join(dir, ".store-*.tmp"))
		if len(names) != 1 {
			return errors.New("no new file")
		}
		f, err := os.Open(names[0])
		held = f
		return err
	}
	start := time.Now()
	_, err := s.Create(key, Draft{Name: "second", Driver: coretest.ID, Values: map[string]string{}})
	writeStep = nil
	took := time.Since(start)
	if held == nil {
		t.Fatal("the new file was not held")
	}
	if !errors.Is(err, errorSharingViolation) {
		t.Fatalf("a save whose new file was held: %v", err)
	}
	// The replace's waits, then the removal's.
	if took < 2*waited() || took > 2*waited()+time.Second {
		t.Fatalf("the save failed after %v", took)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".store-*.tmp"))
	if len(left) != 1 {
		t.Fatalf("while held: %v", left)
	}
	// Removed at the next open, even while it is still held? It cannot be
	// on Windows: the open leaves it, and is not refused for it.
	if _, err := OpenStore(dir, cheap); err != nil {
		t.Fatalf("an open while the new file is held: %v", err)
	}
	held.Close()
	if _, err := OpenStore(dir, cheap); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".store-*")); len(left) != 0 {
		t.Fatalf("left behind after the next open: %v", left)
	}
	if now, _ := os.ReadFile(filepath.Join(dir, StoreFile)); !bytes.Equal(now, before) {
		t.Fatal("the store file was changed")
	}
}

// A new file held for a moment after the replace failed for another reason is
// removed all the same: the removal waits as the replace does.
func TestTheRemovalOfTheNewFileWaitsForAHandle(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, ".store-5.tmp")
	if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		f.Close()
	}()
	if err := removeFile(name); err != nil {
		t.Fatalf("a file held for a moment: %v", err)
	}
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("still there: %v", err)
	}
}
