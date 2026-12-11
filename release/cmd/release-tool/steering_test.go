package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sign runs the build only when each file that runs or steers it from the
// working tree is byte for byte the commit's: a file marked skip-worktree or
// assume-unchanged, whose change git status does not show, is refused before
// the script runs, and so is a working file that a replace object makes git
// read as the commit's.
func TestSignRefusesAWorkingFileThatIsNotTheCommits(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	t.Setenv("CDM_TEST_RAN", filepath.ToSlash(ran))
	rebuilt := t.TempDir()
	if err := os.WriteFile(filepath.Join(rebuilt, "made.tar.gz"), []byte("archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CDM_TEST_REBUILT", filepath.ToSlash(rebuilt))
	changed := "#!/bin/sh\n: >\"$CDM_TEST_RAN\"\nexit 0\n"

	// The list is the test's own, so that a file left out of steeringFiles
	// is a failure here and not a case fewer.
	for _, name := range []string{"release/build.sh", "release/export.sh", "release/toolchain", "go.mod"} {
		for _, mark := range []string{"--skip-worktree", "--assume-unchanged"} {
			t.Run(name+" "+mark, func(t *testing.T) {
				root, head, git := signRepositoryGit(t)
				git("update-index", mark, name)
				if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(changed), 0o755); err != nil {
					t.Fatal(err)
				}
				if out := git("status", "--porcelain"); out != "" {
					t.Fatalf("git status shows the change: %q", out)
				}
				t.Chdir(root)
				_, done, err := rebuildFromRepository(testVersion, head)
				if err == nil {
					done()
					t.Fatal("a changed working file was not refused")
				}
				if !strings.Contains(err.Error(), "the working tree's "+name+" is not the commit's") {
					t.Fatalf("the refusal: %v", err)
				}
				if _, err := os.Lstat(ran); err == nil {
					t.Fatal("the build ran")
				}
			})
		}
	}

	t.Run("replaced", func(t *testing.T) {
		root, head, git := signRepositoryGit(t)
		path := filepath.Join(root, "release", "build.sh")
		if err := os.WriteFile(path, []byte(changed), 0o755); err != nil {
			t.Fatal(err)
		}
		other := git("hash-object", "-w", "release/build.sh")
		git("replace", git("rev-parse", head+":release/build.sh"), other)
		if got := git("cat-file", "blob", head+":release/build.sh"); got != strings.TrimSpace(changed) {
			t.Fatalf("the replace object does not take effect: %q", got)
		}
		t.Chdir(root)
		_, done, err := rebuildFromRepository(testVersion, head)
		if err == nil {
			done()
			t.Fatal("a working file the replace object vouches for was not refused")
		}
		if !strings.Contains(err.Error(), "the working tree's release/build.sh is not the commit's") {
			t.Fatalf("the refusal: %v", err)
		}
		if _, err := os.Lstat(ran); err == nil {
			t.Fatal("the build ran")
		}
	})

	t.Run("missing", func(t *testing.T) {
		root, _, git := signRepositoryGit(t)
		git("rm", "-q", "go.mod")
		git("commit", "-q", "-m", "without go.mod")
		git("tag", "-f", testVersion)
		head := git("rev-parse", "HEAD")
		t.Chdir(root)
		_, done, err := rebuildFromRepository(testVersion, head)
		if err == nil {
			done()
			t.Fatal("a commit without go.mod was not refused")
		}
		if !strings.Contains(err.Error(), "does not hold go.mod") {
			t.Fatalf("the refusal: %v", err)
		}
		if _, err := os.Lstat(ran); err == nil {
			t.Fatal("the build ran")
		}
	})

	// The files are the commit's: the build runs.
	root, head := signRepository(t)
	t.Chdir(root)
	_, done, err := rebuildFromRepository(testVersion, head)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if _, err := os.Lstat(ran); err != nil {
		t.Fatal("the build did not run")
	}
}

// The variables that point git at another repository or other objects, and
// the one that turns replace objects back on, do not
// reach the git that reads the commit's blobs, whatever their spelling; the
// others do.
func TestTheBlobsAreReadWithoutTheVariablesThatPointGitElsewhere(t *testing.T) {
	env := []string{"PATH=/bin", "GIT_DIR=/x", "git_work_tree=/x", "GIT_COMMON_DIR=/x", "GIT_INDEX_FILE=/x",
		"GIT_OBJECT_DIRECTORY=/x", "GIT_ALTERNATE_OBJECT_DIRECTORIES=/x", "GIT_REPLACE_REF_BASE=x",
		"GIT_NAMESPACE=x", "GIT_NO_REPLACE_OBJECTS=", "GIT_TRACE=0", "HOME=/h"}
	got := withoutGitPointers(env)
	if want := []string{"PATH=/bin", "GIT_TRACE=0", "HOME=/h"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	// With GIT_DIR pointing at another repository, the blob is still the
	// one of the repository sign runs in.
	root, head := signRepository(t)
	other, _ := signRepository(t)
	if err := os.WriteFile(filepath.Join(other, "go.mod"), []byte("module example.test/other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_NO_REPLACE_OBJECTS", "")
	blob, err := gitBlob(root, head, "go.mod")
	if err != nil || string(blob) != "module example.test/x\n" {
		t.Fatalf("the blob: %q %v", blob, err)
	}
}

// release/build.sh refuses a tree in which a file is marked skip-worktree or
// assume-unchanged, before it reads or runs anything of the tree (the
// toolchains' check reads release/toolchain and go.mod).
func TestTheBuildRefusesFilesMarkedSoThatGitStatusDoesNotLook(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, mark string, env ...string) (string, error) {
		root, _, git := signRepositoryGit(t)
		if err := os.WriteFile(filepath.Join(root, "release", "build.sh"), script, 0o755); err != nil {
			t.Fatal(err)
		}
		git("add", "release/build.sh")
		git("commit", "-q", "-m", "the build script")
		git("tag", "-f", testVersion)
		if mark != "" {
			git("update-index", mark, "release/toolchain")
			if err := os.WriteFile(filepath.Join(root, "release", "toolchain"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		empty := filepath.Join(t.TempDir(), "gitconfig")
		if err := os.WriteFile(empty, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "release/build.sh", testVersion, filepath.ToSlash(filepath.Join(t.TempDir(), "out")))
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+empty, "TMPDIR="+filepath.ToSlash(t.TempDir()))
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, c := range []struct{ mark, letter string }{{"--skip-worktree", "S "}, {"--assume-unchanged", "h "}} {
		t.Run(c.mark, func(t *testing.T) {
			out, err := run(t, c.mark)
			if err == nil || !strings.Contains(out, "are marked skip-worktree or assume-unchanged") ||
				!strings.Contains(out, c.letter+"release/toolchain") {
				t.Fatalf("not refused: %v\n%s", err, out)
			}
			if strings.Contains(out, "checking the toolchains") || strings.Contains(out, ", tag "+testVersion) {
				t.Fatalf("the build went on past the check:\n%s", out)
			}
		})
	}
	// No mark: the check passes (and the build stops later, at the
	// toolchains of the test repository).
	out, _ := run(t, "")
	if strings.Contains(out, "are marked") || !strings.Contains(out, ", tag "+testVersion) {
		t.Fatalf("a clean tree:\n%s", out)
	}
}

// fakeToolchain stands in for go, node and npm in release/build.sh's test of
// the settings the build gives them: each writes a line of what it was given
// into $CDM_TEST_TOOLS (its name, GOCACHEPROG, NODE_OPTIONS, and whether the
// npm settings files it is pointed at are empty files, and the same one);
// go answers its version as the test repository's go.mod asks, and npm
// fails, so that the build stops there.
const fakeToolchain = `#!/bin/sh
u=${NPM_CONFIG_USERCONFIG:-}
g=${NPM_CONFIG_GLOBALCONFIG:-}
files=no
[ -n "$u" ] && [ -n "$g" ] && [ -f "$u" ] && [ ! -s "$u" ] && [ -f "$g" ] && [ ! -s "$g" ] && [ "$u" != "$g" ] && files=empty
echo "${0##*/} GOCACHEPROG=${GOCACHEPROG:-} NODE_OPTIONS=${NODE_OPTIONS:-} npmrc=$files" >>"$CDM_TEST_TOOLS"
case ${0##*/} in
go) echo go ;;
npm) exit 1 ;;
esac
`

// release/build.sh gives go no program in the place of its cache, gives
// node no options of the account's, and points npm at empty settings files
// of its own in the place of the account's and the installation's.
func TestTheBuildClearsTheAccountsSettingsOfItsToolchains(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"go", "node", "npm"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(fakeToolchain), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tools := filepath.Join(t.TempDir(), "tools")
	user := filepath.Join(t.TempDir(), "npmrc")
	if err := os.WriteFile(user, []byte("ignore-scripts=false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	root, _, git := signRepositoryGit(t)
	if err := os.WriteFile(filepath.Join(root, "release", "build.sh"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	git("add", "release/build.sh")
	git("commit", "-q", "-m", "the build script")
	git("tag", "-f", testVersion)
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "release/build.sh", testVersion, filepath.ToSlash(filepath.Join(t.TempDir(), "out")))
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+empty, "TMPDIR="+filepath.ToSlash(t.TempDir()),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "CDM_TEST_TOOLS="+filepath.ToSlash(tools),
		"GOCACHEPROG=a-program", "NODE_OPTIONS=--require=a-module",
		"NPM_CONFIG_USERCONFIG="+filepath.ToSlash(user), "NPM_CONFIG_GLOBALCONFIG="+filepath.ToSlash(user))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "npm is not found") {
		t.Fatalf("the build did not stop at npm: %v\n%s", err, out)
	}
	seen, err := os.ReadFile(tools)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(seen)), "\n")
	for _, name := range []string{"go", "node", "npm"} {
		want := name + " GOCACHEPROG= NODE_OPTIONS= npmrc=empty"
		if !slices.Contains(lines, want) {
			t.Errorf("%s was not given its settings as the build's: %q", name, lines)
		}
	}
}
