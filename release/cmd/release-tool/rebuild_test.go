package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// sign compares the archive and the manifest with what the build of the
// commit gives, byte for byte, before it reads the private key, and removes
// the build's files whatever the answer.
func TestSignComparesWithTheBuildOfTheCommit(t *testing.T) {
	dir, archive, manPath, m := release(t, "0.1.0")
	keys := filepath.Join(dir, "keys")
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	priv, pub := filepath.Join(keys, "k.pem"), filepath.Join(keys, "k.pub.pem")
	if err := keygen([]string{"-private", priv, "-public", pub}); err != nil {
		t.Fatal(err)
	}
	honest := rebuildGives(t, archive, manPath)
	gives := rebuild
	var asked []string
	removed := 0
	rebuild = func(version, commit string) (string, func(), error) {
		asked = append(asked, version+" "+commit)
		built, _, err := gives(version, commit)
		return built, func() { removed++ }, err
	}
	data, _ := os.ReadFile(archive)
	text, _ := os.ReadFile(manPath)
	put := func(name string, b []byte) {
		t.Helper()
		if b == nil {
			_ = os.Remove(filepath.Join(honest, name))
			return
		}
		if err := os.WriteFile(filepath.Join(honest, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	flipped := append([]byte(nil), data...)
	flipped[len(flipped)/2] ^= 1
	for _, c := range []struct {
		name         string
		archive, man []byte
		want         string
	}{
		{"one byte of the archive differs", flipped, text, "is not what a build of commit " + m.Commit + " gives: they differ at byte"},
		{"the archive is longer", append(append([]byte(nil), data...), 0), text, "gives: one ends at byte"},
		{"the build made no such archive", nil, text, "is not what a build of commit"},
		{"the manifest differs", data, []byte(strings.Replace(string(text), "linux", "linuy", 1)), "the manifest is not what a build of commit"},
		{"the build wrote no manifest", data, nil, "wrote no manifest of this archive"},
	} {
		put(m.Archive, c.archive)
		put(filepath.Base(manPath), c.man)
		removed = 0
		err := sign([]string{"-key", priv, "-public-key", pub, manPath, archive})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, err := os.Lstat(manPath + ".sig"); err == nil {
			t.Fatalf("%s: a signature was written", c.name)
		}
		if removed != 1 {
			t.Fatalf("%s: the build's files were removed %d times", c.name, removed)
		}
	}
	if len(asked) == 0 || asked[0] != m.Version+" "+m.Commit {
		t.Fatalf("the build asked for: %q", asked)
	}

	// A build that fails: refused before the private key is read (a key
	// file that is not there is not even looked for).
	rebuild = func(string, string) (string, func(), error) { return "", nil, errors.New("the build failed") }
	err := sign([]string{"-key", filepath.Join(keys, "absent.pem"), "-public-key", pub, manPath, archive})
	if err == nil || !strings.Contains(err.Error(), "cannot be compared with a build of commit") || strings.Contains(err.Error(), "absent") {
		t.Fatalf("a failed build: %v", err)
	}

	// The same bytes: signed, and the build's files removed.
	rebuild = func(version, commit string) (string, func(), error) {
		built, _, err := gives(version, commit)
		return built, func() { removed++ }, err
	}
	put(m.Archive, data)
	put(filepath.Base(manPath), text)
	removed = 0
	if err := sign([]string{"-key", priv, "-public-key", pub, manPath, archive}); err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("the build's files were removed %d times", removed)
	}
}

// The build of the commit is release/build.sh, run at the top of the
// repository sign runs in, checked out at the manifest's commit, for the
// manifest's version, with its temporary and output folders inside a folder
// only this account may enter, which is removed afterwards.
func TestTheBuildOfTheCommitRunsInAFolderNoOtherAccountMayEnter(t *testing.T) {
	root, head := signRepository(t)
	rebuilt := t.TempDir()
	if err := os.WriteFile(filepath.Join(rebuilt, "made.tar.gz"), []byte("archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv("CDM_TEST_REBUILT", filepath.ToSlash(rebuilt))
	t.Setenv("CDM_TEST_SEEN", filepath.ToSlash(seen))
	t.Setenv("GOCACHEPROG", "a-program-of-the-account")
	t.Chdir(filepath.Join(root, "release"))

	out, done, err := rebuildFromRepository(testVersion, head)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(done) // should the test fail before it calls done itself
	private := filepath.Dir(out)
	if got, err := os.ReadFile(filepath.Join(out, "made.tar.gz")); err != nil || string(got) != "archive" {
		t.Fatalf("the build's output: %q %v", got, err)
	}
	if err := checkPrivateDir(private); err != nil {
		t.Fatalf("the build's folder: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(private), "cdm-sign-") || filepath.Base(out) != "out" {
		t.Fatalf("the folders: %s", out)
	}
	// The shell that comes with git on Windows shows TMPDIR, TMP and TEMP
	// in its own spelling (/tmp/... for the account's temporary folder).
	// The temporary folder is given under each of its names, and the build
	// cache is a folder of its own beside it, new and empty, with no program
	// in its place.
	lines, _ := os.ReadFile(seen)
	given := strings.Split(string(lines), "\n")
	if len(given) != 9 || given[0] != testVersion || given[2] != "yes" {
		t.Fatalf("the build was given %q", lines)
	}
	for i, name := range map[int]string{1: "TMPDIR", 3: "TMP", 4: "TEMP", 5: "GOTMPDIR"} {
		if !strings.HasSuffix(given[i], "/"+filepath.Base(private)+"/tmp") {
			t.Errorf("the build was given %s=%q", name, given[i])
		}
	}
	if !strings.HasSuffix(given[6], "/"+filepath.Base(private)+"/gocache") {
		t.Errorf("the build was given GOCACHE=%q", given[6])
	}
	if given[7] != "" {
		t.Errorf("the build was given GOCACHEPROG=%q", given[7])
	}
	if entries, err := os.ReadDir(filepath.Join(private, "gocache")); err != nil || len(entries) != 0 {
		t.Errorf("the build cache: %v %v", entries, err)
	}
	done()
	if _, err := os.Lstat(private); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the build's folder is still there: %v", err)
	}

	// Another commit than the one checked out: no build.
	os.Remove(seen)
	other := strings.Repeat("0", 40)
	if _, _, err := rebuildFromRepository(testVersion, other); err == nil || !strings.Contains(err.Error(), head) || !strings.Contains(err.Error(), other) {
		t.Fatalf("another commit: %v", err)
	}
	if _, err := os.Lstat(seen); err == nil {
		t.Fatal("the build ran for another commit")
	}

	// A build that fails: its folder is removed.
	t.Setenv("CDM_TEST_FAIL", "1")
	if _, _, err := rebuildFromRepository(testVersion, head); err == nil || !strings.Contains(err.Error(), "release/build.sh "+testVersion+" failed") {
		t.Fatalf("a failed build: %v", err)
	}
	lines, _ = os.ReadFile(seen)
	given = strings.Split(string(lines), "\n")
	if len(given) != 9 || !strings.HasSuffix(given[1], "/tmp") {
		t.Fatalf("the failed build was given %q", lines)
	}
	failed := filepath.Join(os.TempDir(), filepath.Base(strings.TrimSuffix(given[1], "/tmp")))
	if failed == private || !strings.HasPrefix(filepath.Base(failed), "cdm-sign-") {
		t.Fatalf("the failed build's folder: %s", failed)
	}
	if _, err := os.Lstat(failed); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the failed build's folder is still there: %v", err)
	}

	// Outside a repository.
	t.Chdir(t.TempDir())
	if _, _, err := rebuildFromRepository(testVersion, head); err == nil || !strings.Contains(err.Error(), "inside a clone of the repository") {
		t.Fatalf("outside a repository: %v", err)
	}
}

// The build's folder lets in the running account only (on Windows, its
// access list names the account and SYSTEM, and is not its parent's); a
// folder that lets others in is refused, and so is a link.
func TestThePrivateFolderLetsNobodyElseIn(t *testing.T) {
	p, err := makePrivateDir()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(p)
	if err := checkPrivateDir(p); err != nil {
		t.Fatal(err)
	}
	if err := createPrivateDir(p); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("a folder that exists was made again: %v", err)
	}
	inner := filepath.Join(p, "tmp")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkPrivateDir(inner); err != nil {
		t.Fatalf("a folder made inside: %v", err)
	}
	// In the temporary folder, a folder takes over its parent's access list
	// on Windows (the Administrators group and SYSTEM besides the account).
	loose := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(loose, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkPrivateDir(loose); err == nil {
		t.Fatal("a folder others may enter was accepted")
	} else {
		t.Logf("refused as it should be: %v", err)
	}
	// Inside the private folder, so that only its kind is wrong.
	link := filepath.Join(p, "link")
	made := os.Symlink(p, link) == nil
	if !made && runtime.GOOS == "windows" {
		// A link needs a privilege there; a junction, which is followed
		// as one, does not.
		made = exec.Command("cmd", "/c", "mklink", "/J", link, p).Run() == nil
	}
	if !made {
		t.Log("no link could be made here; the link case is not tried")
	} else if err := checkPrivateDir(link); err == nil {
		t.Fatal("a link to the folder was followed")
	}
}

// A folder that came out letting others in (a file system that ignores the
// mode or the access list asked for) is refused and removed: the build never
// runs in it.
func TestAFolderThatCameOutOpenIsRefused(t *testing.T) {
	var made string
	old := createDir
	createDir = func(path string) error {
		made = path
		if err := os.Mkdir(path, 0o755); err != nil {
			return err
		}
		if runtime.GOOS != "windows" {
			return os.Chmod(path, 0o755)
		}
		return nil // it takes over its parent's access list there
	}
	t.Cleanup(func() { createDir = old })
	if p, err := makePrivateDir(); err == nil {
		os.RemoveAll(p)
		t.Fatal("a folder others may enter was taken for the build")
	} else if !strings.Contains(err.Error(), "fails its own check") {
		t.Fatalf("refused for another reason: %v", err)
	}
	if _, err := os.Lstat(made); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refused folder is still there: %v", err)
	}
}

func TestSameFileSaysWhereTwoFilesDiffer(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	block := make([]byte, 64<<10)
	for i := range block {
		block[i] = byte(i)
	}
	a := write("a", append(append([]byte(nil), block...), block...))
	if err := sameFile(a, write("same", append(append([]byte(nil), block...), block...))); err != nil {
		t.Fatal(err)
	}
	other := append(append([]byte(nil), block...), block...)
	other[70000] ^= 1
	if err := sameFile(a, write("other", other)); err == nil || err.Error() != "they differ at byte 70000" {
		t.Fatalf("one byte: %v", err)
	}
	for _, n := range []int{0, 1, 64 << 10, 64<<10 + 1, 128<<10 - 1} {
		if err := sameFile(a, write("short", other[:n])); err == nil {
			t.Fatalf("%d bytes against %d: the same", n, 128<<10)
		}
		if err := sameFile(write("short", block[:0]), write("short2", block[:0])); err != nil {
			t.Fatal(err)
		}
	}
	if err := sameFile(write("long", append(append(append([]byte(nil), block...), block...), 7)), a); err == nil ||
		err.Error() != "one ends at byte 131072, the other goes on" {
		t.Fatalf("a longer file: %v", err)
	}
	if err := sameFile(a, filepath.Join(dir, "absent")); err == nil {
		t.Fatal("a file that is not there")
	}
}
