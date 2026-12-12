package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// rebuild builds the release of version again from commit, and returns the
// folder that holds the files the build wrote (the archives and the
// manifests) and a function that removes everything the build made. sign
// compares the archive and the manifest it is handed with the ones there.
// Tests replace it.
var rebuild = rebuildFromRepository

// rebuildFromRepository runs release/build.sh, the one way a release is
// built, in the repository the tool is run in, which must be checked out at
// commit (the script refuses a tree that is not exactly its commit, and a tag
// version that does not name it). The script exports the commit afresh and
// builds from the export, never from the working tree. Its temporary folder,
// its build cache and its output folder are all inside a new folder only the
// running account may enter (createPrivateDir), so no other account can
// change the export, the build or its result while it runs. The temporary
// folder is given under every name the tools read it by (TMPDIR for the
// shell, mktemp and the tools on Unix; TMP and TEMP for Go and npm on
// Windows; GOTMPDIR for the go command's own files), and the build cache
// (GOCACHE) is a new, empty folder: nothing checks a cache's content, so
// nothing of an earlier build is used, and every package is compiled afresh;
// GOCACHEPROG, a program the go command would use in the place of the cache,
// is cleared. Before the script runs, the files that run or steer it from
// the working tree must be the commit's (checkSteeringFiles). Its output is
// shown on the standard error.
func rebuildFromRepository(version, commit string) (dir string, done func(), err error) {
	root, err := gitLine("", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", nil, fmt.Errorf("sign is run inside a clone of the repository, checked out at the manifest's commit: %w", err)
	}
	head, err := gitLine(root, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", nil, err
	}
	if head != commit {
		return "", nil, fmt.Errorf("the clone at %s is checked out at commit %s, and the manifest names %s", root, head, commit)
	}
	if err := checkSteeringFiles(root, commit); err != nil {
		return "", nil, err
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return "", nil, errors.New("release/build.sh needs a POSIX shell, sh, which is not found (on Windows, run sign from the shell that comes with git)")
	}
	private, err := makePrivateDir()
	if err != nil {
		return "", nil, fmt.Errorf("no folder only this account may enter could be made for the build: %w", err)
	}
	done = func() { os.RemoveAll(private) }
	tmp, cache, out := filepath.Join(private, "tmp"), filepath.Join(private, "gocache"), filepath.Join(private, "out")
	for _, d := range []string{tmp, cache} {
		if err := os.Mkdir(d, 0o700); err != nil {
			done()
			return "", nil, err
		}
	}
	fmt.Fprintf(os.Stderr, "release-tool sign: building commit %s again in %s, to compare\n", commit, private)
	cmd := exec.Command(sh, "release/build.sh", version, filepath.ToSlash(out))
	cmd.Dir = root
	cmd.Env = append(os.Environ(), buildEnv(tmp, cache)...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		done()
		return "", nil, fmt.Errorf("release/build.sh %s failed (its output is above): %w", version, err)
	}
	return out, done, nil
}

// buildEnv is what the build of the commit is given beside the environment
// sign runs in: the temporary folder tmp under each of its names, and the
// build cache cache, with no program in its place (GOCACHEPROG empty is
// none). (Where a name is set already, the last one counts.)
func buildEnv(tmp, cache string) []string {
	t := filepath.ToSlash(tmp)
	return []string{"TMPDIR=" + t, "TMP=" + t, "TEMP=" + t, "GOTMPDIR=" + t, "GOCACHE=" + filepath.ToSlash(cache), "GOCACHEPROG="}
}

// steeringFiles are the files of the working tree that run or steer the
// build before it exports the commit: the two scripts, and what build.sh
// reads from the tree (the toolchains' versions, and go.mod's go line).
var steeringFiles = []string{"release/build.sh", "release/export.sh", "release/toolchain", "go.mod"}

// checkSteeringFiles refuses unless each of steeringFiles in the working
// tree at root is byte for byte its blob in commit, read with replace
// objects off. build.sh refuses a tree that is not exactly its commit, but
// it is itself one of these files, and a file marked skip-worktree or
// assume-unchanged hides its changes from git status.
func checkSteeringFiles(root, commit string) error {
	for _, name := range steeringFiles {
		blob, err := gitBlob(root, commit, name)
		if err != nil {
			return fmt.Errorf("the commit %s does not hold %s, which the build runs or reads: %w", commit, name, err)
		}
		have, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return fmt.Errorf("the working tree's %s cannot be read: %w", name, err)
		}
		if !bytes.Equal(have, blob) {
			return fmt.Errorf("the working tree's %s is not the commit's (a file marked skip-worktree or assume-unchanged "+
				"hides its changes from git status), and the build would run or read it; restore it, or use a fresh clone", name)
		}
	}
	return nil
}

// gitBlob reads the blob of path in commit, as it is stored: with replace
// objects off, and none of the variables that point git at another
// repository or other objects.
func gitBlob(root, commit, path string) ([]byte, error) {
	cmd := exec.Command("git", "cat-file", "blob", commit+":"+path)
	cmd.Dir = root
	cmd.Env = append(withoutGitPointers(os.Environ()), "GIT_NO_REPLACE_OBJECTS=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// withoutGitPointers is env without the variables that point git at another
// repository or other objects, and the one that turns replace objects on or
// off (the "git" manual, ENVIRONMENT VARIABLES). (cat-file is built into
// git: GIT_EXEC_PATH, where git finds the programs of other commands, does
// not reach it.)
func withoutGitPointers(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_REPLACE_REF_BASE", "GIT_NAMESPACE",
			"GIT_NO_REPLACE_OBJECTS":
			continue
		}
		out = append(out, kv)
	}
	return out
}

// gitLine runs git in dir (the working folder when dir is empty) and returns
// the one line it prints.
func gitLine(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// createDir makes the folder for makePrivateDir (createPrivateDir; tests
// replace it with one that makes a folder others may enter).
var createDir = createPrivateDir

// makePrivateDir makes a new folder of a random name in the system's
// temporary folder that only the running account may enter, and checks it as
// made: a file system that does not keep what was asked (a mode it ignores,
// an access list it does not hold) is refused, and the folder removed.
func makePrivateDir() (string, error) {
	for range 10 {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		path := filepath.Join(os.TempDir(), "cdm-sign-"+hex.EncodeToString(b))
		err := createDir(path)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := checkPrivateDir(path); err != nil {
			os.RemoveAll(path)
			return "", fmt.Errorf("the folder made fails its own check, and is removed: %w", err)
		}
		return path, nil
	}
	return "", errors.New("ten new names were all taken")
}

// sameFile says why the files a and b differ, or nil when they hold the same
// bytes.
func sameFile(a, b string) error {
	fa, err := os.Open(a)
	if err != nil {
		return err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return err
	}
	defer fb.Close()
	ba, bb := make([]byte, 64<<10), make([]byte, 64<<10)
	var at int64
	for {
		na, ea := io.ReadFull(fa, ba)
		nb, eb := io.ReadFull(fb, bb)
		if ea != nil && ea != io.EOF && ea != io.ErrUnexpectedEOF {
			return ea
		}
		if eb != nil && eb != io.EOF && eb != io.ErrUnexpectedEOF {
			return eb
		}
		n := min(na, nb)
		if !bytes.Equal(ba[:n], bb[:n]) {
			return fmt.Errorf("they differ at byte %d", at+int64(firstDifference(ba[:n], bb[:n])))
		}
		if na != nb {
			return fmt.Errorf("one ends at byte %d, the other goes on", at+int64(n))
		}
		if na < len(ba) {
			return nil
		}
		at += int64(na)
	}
}

func firstDifference(a, b []byte) int {
	for i := range a {
		if a[i] != b[i] {
			return i
		}
	}
	return -1
}
