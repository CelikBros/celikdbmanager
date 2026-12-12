package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGo stands in for go in release/export.sh's tests: it takes only
// "mod verify", writes the folder it runs in into $CDM_TEST_GO_RAN, and fails
// when $CDM_TEST_MODS_CHANGED is set, as go mod verify does for a module
// cache whose unpacked folders or zips are not what the cache recorded when
// it downloaded them (it does not read go.sum; the build ties the recorded
// hashes to go.sum, TestTheBuildRefusesAModuleThatIsNotWhatGoSumSays).
const fakeGo = `#!/bin/sh
[ "$*" = "mod verify" ] || exit 3
pwd >"$CDM_TEST_GO_RAN"
if [ -n "${CDM_TEST_MODS_CHANGED:-}" ]; then
	echo "example.test/m v1.0.0: dir has been modified" >&2
	exit 1
fi
echo "all modules verified"
`

// fakeTar stands in for tar in release/export.sh's tests: it runs the tar
// found after it on the path, and then, when $CDM_TEST_EXTRA is "file" or
// "folder", adds one more of those to the folder it unpacked into, as an
// export that holds more than the commit would.
const fakeTar = `#!/bin/sh
PATH=${PATH#*:}
tar "$@" || exit
case "${CDM_TEST_EXTRA:-}" in
file) echo extra >extra.txt ;;
folder) mkdir empty ;;
esac
`

// exportRepo is a repository for release/export.sh's tests.
type exportRepo struct {
	t      *testing.T
	root   string
	empty  string
	goRan  string
	script string
	env    []string
}

// newExportRepo makes a repository with one commit of files (name:
// content), made with no settings of this computer's git.
func newExportRepo(t *testing.T, files map[string]string) *exportRepo {
	t.Helper()
	for _, tool := range []string{"git", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not found: %v", tool, err)
		}
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "export.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for name, script := range map[string]string{"go": fakeGo, "tar": fakeTar} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := &exportRepo{t: t, root: t.TempDir(), empty: filepath.Join(t.TempDir(), "gitconfig"),
		goRan: filepath.Join(t.TempDir(), "go-ran"), script: script}
	if err := os.WriteFile(r.empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CDM_TEST_GO_RAN="+filepath.ToSlash(r.goRan), "CDM_TEST_MODS_CHANGED=", "CDM_TEST_EXTRA=")
	for name, content := range files {
		r.write(name, content)
	}
	r.git("init", "-q")
	r.git("add", ".")
	r.git("commit", "-q", "-m", "a commit")
	return r
}

func (r *exportRepo) write(name, content string) {
	r.t.Helper()
	p := filepath.Join(r.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// git runs git in the repository with no settings of this computer's.
func (r *exportRepo) git(args ...string) string {
	r.t.Helper()
	return r.gitIn("", args...)
}

// gitIn is git with stdin as its standard input.
func (r *exportRepo) gitIn(stdin string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Dir = r.root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+r.empty,
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// path is the PATH the script is run with (the stand-ins first).
func (r *exportRepo) path() string {
	for i := len(r.env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(r.env[i], "PATH="); ok {
			return v
		}
	}
	return ""
}

// export runs release/export.sh for HEAD into a new folder, with env added to
// the environment, and returns the folder, what the script printed and
// whether it succeeded.
func (r *exportRepo) export(env ...string) (dest, out string, ok bool) {
	r.t.Helper()
	dest = filepath.Join(r.t.TempDir(), "src")
	os.Remove(r.goRan)
	cmd := exec.Command("sh", filepath.ToSlash(r.script), r.git("rev-parse", "HEAD"), filepath.ToSlash(dest))
	cmd.Dir = r.root
	cmd.Env = append(append([]string(nil), r.env...), env...)
	b, err := cmd.CombinedOutput()
	return dest, string(b), err == nil
}

// The commit's files are exported as they are, and nothing else; go mod
// verify runs in the export.
func TestTheExportIsTheCommit(t *testing.T) {
	files := map[string]string{
		".gitattributes": "* text=auto\n*.txt text eol=lf\n",
		"a.txt":          "line one\nline two\n",
		"dir/b.go":       "package b\n",
		"dir/deep/c.sh":  "#!/bin/sh\necho c\n",
		"d.bin":          "\x00\x01\r\n\xff",
	}
	r := newExportRepo(t, files)
	dest, out, ok := r.export()
	if !ok {
		t.Fatalf("a plain commit: %s", out)
	}
	for name, content := range files {
		if got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(name))); err != nil || string(got) != content {
			t.Errorf("%s exported as %q %v", name, got, err)
		}
	}
	ran, _ := os.ReadFile(r.goRan)
	if !strings.HasSuffix(strings.TrimSpace(string(ran)), "/src") {
		t.Errorf("go mod verify ran in %q", ran)
	}
	// A folder that exists already is not used.
	if err := os.MkdirAll(filepath.Join(r.root, "..", "taken"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.ToSlash(r.script), r.git("rev-parse", "HEAD"), filepath.ToSlash(filepath.Join(r.root, "..", "taken")))
	cmd.Dir = r.root
	cmd.Env = r.env
	if b, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(b), "exists") {
		t.Fatalf("a folder that exists: %v %s", err, b)
	}
}

// What the repository's own settings or the commit's attributes would change
// in the export is refused: an export rule (export-ignore) of the
// repository's settings, and an export-subst, line ends, an ident or an
// encoding of the commit's own .gitattributes; and a repository whose settings name a filter driver, or
// that has attributes of its own, grafts, alternates or a shallow history,
// is refused before anything is exported.
func TestAnExportThatIsNotTheCommitIsRefused(t *testing.T) {
	for _, c := range []struct {
		name   string
		files  map[string]string
		change func(r *exportRepo)
		want   string
	}{
		{"a file left out by an attributes file the repository's settings name", map[string]string{"a.txt": "a\n", "b.txt": "b\n"},
			func(r *exportRepo) {
				r.write(".git/elsewhere", "a.txt export-ignore\n")
				r.git("config", "core.attributesFile", filepath.ToSlash(filepath.Join(r.root, ".git", "elsewhere")))
			}, "missing from the export"},
		{"the repository's own attributes", map[string]string{"a.txt": "a\n", "b.txt": "b\n"},
			func(r *exportRepo) { r.write(".git/info/attributes", "a.txt export-ignore\n") }, "has attributes of its own"},
		{"a filter driver of the repository's settings", map[string]string{"a.txt": "abc\n"},
			func(r *exportRepo) { r.git("config", "filter.up.smudge", "tr a-z A-Z") }, "name filter drivers (filter.up.smudge"},
		{"a filter driver of a file the repository's settings include", map[string]string{"a.txt": "abc\n"},
			func(r *exportRepo) {
				r.write(".git/more", "[filter \"up\"]\n\tclean = cat\n")
				r.git("config", "include.path", "more")
			}, "name filter drivers (filter.up.clean"},
		{"grafts", map[string]string{"a.txt": "a\n"}, func(r *exportRepo) { r.write(".git/info/grafts", "") }, "has grafts"},
		{"alternates", map[string]string{"a.txt": "a\n"},
			func(r *exportRepo) { r.write(".git/objects/info/alternates", "") }, "reads objects from another one"},
		{"a shallow clone", map[string]string{"a.txt": "a\n"}, func(r *exportRepo) { r.write(".git/shallow", "") }, "a shallow clone"},
		{"a file changed by the commit's own export-subst", map[string]string{".gitattributes": "v.txt export-subst\n", "v.txt": "$Format:%H$\n"},
			nil, "byte for byte"},
		// The commit's own attributes that convert a file on its way out
		// (git archive writes the converted bytes; a hash taken with the
		// same conversions turns them back and agrees with the blob, so only
		// a hash of the bytes as they are finds them).
		{"line ends the commit's own attributes give", map[string]string{".gitattributes": "*.txt text eol=crlf\n", "a.txt": "a\nb\n"},
			nil, "byte for byte"},
		{"an ident the commit's own attributes expand", map[string]string{".gitattributes": "*.txt ident\n", "a.txt": "$Id$\n"},
			nil, "byte for byte"},
		{"an encoding the commit's own attributes give", map[string]string{".gitattributes": "*.txt working-tree-encoding=UTF-16LE\n", "a.txt": "ab\n\x00"},
			nil, "byte for byte"},
		{"a link", map[string]string{"a.txt": "a\n"}, func(r *exportRepo) {
			oid := r.git("hash-object", "-w", "a.txt")
			r.git("update-index", "--add", "--cacheinfo", "120000,"+oid+",link")
			r.git("commit", "-q", "-m", "a link")
		}, "other than regular files"},
		{"a name outside printable ASCII", map[string]string{"caf\u00e9.txt": "a\n"}, nil, "path git quotes"},
		{"a name with a line end", map[string]string{"a.txt": "a\n"}, func(r *exportRepo) {
			// Made as a tree: git does not take the name from a folder on
			// every system.
			oid := r.git("hash-object", "-w", "a.txt")
			tree := r.gitIn("100644 blob "+oid+"\ta.txt\x00100644 blob "+oid+"\tx\ny\x00", "mktree", "-z")
			r.git("update-ref", "HEAD", r.git("commit-tree", tree, "-p", "HEAD", "-m", "a name with a line end"))
		}, "path git quotes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newExportRepo(t, c.files)
			if c.change != nil {
				c.change(r)
			}
			_, out, ok := r.export()
			if ok || !strings.Contains(out, "refused: ") || !strings.Contains(out, c.want) {
				t.Fatalf("taken, or refused for another reason (want %q):\n%s", c.want, out)
			}
		})
	}
}

// The system's and the account's git settings, and settings given through
// the environment, do not reach the export: each here would leave every file
// out of it, and the export is taken. (Attributes from another tree,
// GIT_ATTR_SOURCE, do not reach git archive at all: it reads the commit's.)
func TestTheExportReadsNoSettingsOfThisComputer(t *testing.T) {
	r := newExportRepo(t, map[string]string{"a.txt": "a\n", "dir/b.txt": "b\n"})
	dir := t.TempDir()
	attributes := filepath.Join(dir, "attributes")
	config := filepath.Join(dir, "config")
	if err := os.WriteFile(attributes, []byte("* export-ignore\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setting := "[core]\n\tattributesFile = " + filepath.ToSlash(attributes) + "\n\tautocrlf = true\n\teol = crlf\n"
	if err := os.WriteFile(config, []byte(setting), 0o600); err != nil {
		t.Fatal(err)
	}
	given := filepath.ToSlash(config)
	// A tree whose .gitattributes leaves every file out.
	blob := r.gitIn("* export-ignore\n", "hash-object", "-w", "--stdin")
	attrTree := r.gitIn("100644 blob "+blob+"\t.gitattributes\n", "mktree")
	for name, env := range map[string][]string{
		"the system's":                 {"GIT_CONFIG_NOSYSTEM=", "GIT_CONFIG_SYSTEM=" + given},
		"the account's":                {"GIT_CONFIG_GLOBAL=" + given},
		"given as git -c gives them":   {"GIT_CONFIG_PARAMETERS='core.attributesfile'='" + filepath.ToSlash(attributes) + "'"},
		"given as numbered variables":  {"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.attributesFile", "GIT_CONFIG_VALUE_0=" + filepath.ToSlash(attributes)},
		"attributes from another tree": {"GIT_ATTR_SOURCE=" + attrTree},
	} {
		if _, out, ok := r.export(env...); !ok {
			t.Errorf("with settings %s: refused:\n%s", name, out)
		}
	}
	// The same settings in the repository's own configuration are read,
	// and the export is refused.
	r.git("config", "core.attributesFile", filepath.ToSlash(attributes))
	if _, out, ok := r.export(); ok || !strings.Contains(out, "missing from the export") {
		t.Fatalf("with the repository's own settings: %s", out)
	}
}

// A filter driver of the repository's settings is refused before the export
// runs it: the reviewer's case, a smudge filter that changes nothing but
// leaves a mark each time it runs, named in .git/info/attributes.
func TestAFilterOfTheRepositoryNeverRuns(t *testing.T) {
	r := newExportRepo(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	mark := filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	r.git("config", "filter.mark.smudge", "sh -c 'echo ran >>\""+mark+"\"; cat'")
	r.write(".git/info/attributes", "*.txt filter=mark\n")
	if _, out, ok := r.export(); ok || !strings.Contains(out, "name filter drivers") {
		t.Fatalf("a filter of the repository's settings: %s", out)
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Fatalf("the filter ran: %v", err)
	}
	// The commit's own .gitattributes naming the filter, with no driver in
	// the settings: nothing runs, and the file is exported as it is.
	r2 := newExportRepo(t, map[string]string{".gitattributes": "*.txt filter=mark\n", "a.txt": "a\n"})
	dest, out, ok := r2.export()
	if !ok {
		t.Fatalf("a filter named by the commit only: %s", out)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "a.txt")); string(got) != "a\n" {
		t.Fatalf("exported as %q", got)
	}
	// An empty attributes file of the repository's own is no attribute.
	r2.write(".git/info/attributes", "")
	if _, out, ok := r2.export(); !ok {
		t.Fatalf("an empty attributes file: %s", out)
	}
}

// A replaced tree (git replace) is not exported: the export is the commit's
// own content (the reviewer's case, where ls-tree, the archive and the byte
// check all read the replacement).
func TestAReplacedTreeIsNotExported(t *testing.T) {
	r := newExportRepo(t, map[string]string{"a.txt": "the commit's own\n"})
	blob := r.gitIn("other content\n", "hash-object", "-w", "--stdin")
	other := r.gitIn("100644 blob "+blob+"\ta.txt\n", "mktree")
	r.git("replace", r.git("rev-parse", "HEAD^{tree}"), other)
	if got := r.git("show", "HEAD:a.txt"); got != "other content" {
		t.Fatalf("the replacement is not in force: %q", got)
	}
	dest, out, ok := r.export()
	if !ok {
		t.Fatalf("a replaced tree: %s", out)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "a.txt")); string(got) != "the commit's own\n" {
		t.Fatalf("exported %q", got)
	}
}

// The variables that point git at another repository, other objects or other
// settings do not reach the export: with each set to another repository's,
// the export is this repository's commit.
func TestTheVariablesThatPointGitElsewhereDoNotReachTheExport(t *testing.T) {
	r := newExportRepo(t, map[string]string{"a.txt": "this one\n"})
	other := newExportRepo(t, map[string]string{"a.txt": "the other one\n"})
	otherGit := filepath.ToSlash(filepath.Join(other.root, ".git"))
	for name, env := range map[string][]string{
		"GIT_DIR":              {"GIT_DIR=" + otherGit},
		"GIT_DIR and its tree": {"GIT_DIR=" + otherGit, "GIT_WORK_TREE=" + filepath.ToSlash(other.root)},
		"GIT_WORK_TREE":        {"GIT_WORK_TREE=" + filepath.ToSlash(other.root)},
		"GIT_COMMON_DIR":       {"GIT_COMMON_DIR=" + otherGit},
		"GIT_OBJECT_DIRECTORY": {"GIT_OBJECT_DIRECTORY=" + otherGit + "/objects"},
		// Every command the export runs is built into git: where git finds
		// the programs of other commands does not matter.
		"GIT_EXEC_PATH": {"GIT_EXEC_PATH=" + filepath.ToSlash(t.TempDir())},
	} {
		dest, out, ok := r.export(env...)
		if !ok {
			t.Errorf("with %s set: refused:\n%s", name, out)
			continue
		}
		if got, _ := os.ReadFile(filepath.Join(dest, "a.txt")); string(got) != "this one\n" {
			t.Errorf("with %s set: exported %q", name, got)
		}
	}
	// Objects of another repository, given as alternates through the
	// environment, are not read: its commit is not found here.
	cmd := exec.Command("sh", filepath.ToSlash(r.script), other.git("rev-parse", "HEAD"), filepath.ToSlash(filepath.Join(t.TempDir(), "src")))
	cmd.Dir = r.root
	cmd.Env = append(append([]string(nil), r.env...), "GIT_ALTERNATE_OBJECT_DIRECTORIES="+otherGit+"/objects")
	if b, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("another repository's commit was exported through alternates:\n%s", b)
	}
	// GIT_CONFIG naming an empty file would make "git config" read that
	// file alone, and the check for filter drivers find none, while the
	// archive still runs the repository's filter.
	r.git("config", "filter.up.smudge", "tr a-z A-Z")
	empty := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, out, ok := r.export("GIT_CONFIG=" + filepath.ToSlash(empty)); ok || !strings.Contains(out, "name filter drivers (filter.up.smudge") {
		t.Fatalf("with GIT_CONFIG set, a filter driver was not refused:\n%s", out)
	}
}

// The system's own attributes (the file git reads unless GIT_ATTR_NOSYSTEM
// is set) do not reach the export.
func TestTheSystemsAttributesDoNotReachTheExport(t *testing.T) {
	// The file's place is fixed when git is built (under its own folder),
	// and no variable moves it; a test does not write there. What is held
	// is that the script sets the variable for its git.
	script, err := os.ReadFile(filepath.Join("..", "..", "export.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "\tGIT_ATTR_NOSYSTEM=1\n") ||
		!strings.Contains(string(script), "export GIT_CONFIG_NOSYSTEM GIT_ATTR_NOSYSTEM") {
		t.Fatal("release/export.sh does not set GIT_ATTR_NOSYSTEM for its git")
	}
}

// A git older than 2.32 (which does not read GIT_CONFIG_GLOBAL, so the
// account's settings would reach the export) is refused.
func TestAnOldGitIsRefused(t *testing.T) {
	r := newExportRepo(t, map[string]string{"a.txt": "a\n"})
	bin := t.TempDir()
	for version, refused := range map[string]bool{"2.31.9": true, "1.99.0": true, "2.32.0": false, "3.0.0": false} {
		fake := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo \"git version " + version + ".test\"; exit 0; fi\nPATH=${PATH#*:}\nexec git \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		_, out, ok := r.export("PATH=" + bin + string(os.PathListSeparator) + r.path())
		if refused && (ok || !strings.Contains(out, "older than 2.32")) {
			t.Errorf("git %s: %s", version, out)
		}
		if !refused && !ok {
			t.Errorf("git %s refused: %s", version, out)
		}
	}
}

// An export that holds a file or a folder the commit does not hold is
// refused (here the unpacking adds one).
func TestAnExportThatHoldsMoreIsRefused(t *testing.T) {
	r := newExportRepo(t, map[string]string{"a.txt": "a\n", "dir/b.txt": "b\n"})
	for extra, want := range map[string]string{"file": "holds files the commit does not hold", "folder": "holds an empty folder"} {
		if _, out, ok := r.export("CDM_TEST_EXTRA=" + extra); ok || !strings.Contains(out, want) {
			t.Errorf("one more %s: %s", extra, out)
		}
	}
}

// A module cache whose folders or zips are not what the cache recorded stops
// the export.
func TestAChangedModuleCacheIsRefused(t *testing.T) {
	r := newExportRepo(t, map[string]string{"go.mod": "module example.test/x\n"})
	if _, out, ok := r.export("CDM_TEST_MODS_CHANGED=1"); ok || !strings.Contains(out, "refused: the module cache's folders or zips are not what the cache recorded") ||
		!strings.Contains(out, "dir has been modified") {
		t.Fatalf("a changed module cache: %s", out)
	}
}

// The second half of what ties the build to go.sum, with the real go and no
// network: go mod verify does not read go.sum (it compares the cache with
// the cache's own record), but loading the packages for the build refuses a
// module whose recorded hash is not the one go.sum gives. A copy of this
// module's go.mod and go.sum, with one line of go.sum spoiled, and a program
// that imports a package of that module.
func TestTheBuildRefusesAModuleThatIsNotWhatGoSumSays(t *testing.T) {
	gomod, err := os.ReadFile(filepath.Join("..", "..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	gosum, err := os.ReadFile(filepath.Join("..", "..", "..", "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	// The hash of the module's files (not of its go.mod) in go.sum.
	line := ""
	for l := range strings.Lines(string(gosum)) {
		if f := strings.Fields(l); len(f) == 3 && f[0] == "golang.org/x/crypto" && !strings.HasSuffix(f[1], "/go.mod") && strings.HasPrefix(f[2], "h1:") {
			line = f[0] + " " + f[1] + " h1:"
		}
	}
	if line == "" {
		t.Fatal("go.sum holds no hash of golang.org/x/crypto's files")
	}
	dir := t.TempDir()
	module := strings.Replace(string(gomod), "module github.com/CelikBros/celikdbmanager", "module example.test/x", 1)
	main := "package main\n\nimport \"golang.org/x/crypto/argon2\"\n\nfunc main() { _ = argon2.IDKey }\n"
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", module)
	write("main.go", main)
	run := func(args ...string) (string, error) {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOSUMDB=off", "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	write("go.sum", string(gosum))
	if out, err := run("list", "-deps", "."); err != nil {
		t.Skipf("the module is not in this computer's module cache, and the test fetches nothing: %v\n%s", err, out)
	}
	i := strings.Index(string(gosum), line) + len(line)
	spoiled := string(gosum[:i]) + map[bool]string{true: "A", false: "B"}[gosum[i] != 'A'] + string(gosum[i+1:])
	write("go.sum", spoiled)
	out, err := run("list", "-deps", ".")
	if err == nil || !strings.Contains(out, "checksum mismatch") || !strings.Contains(out, "SECURITY ERROR") {
		t.Fatalf("a spoiled go.sum line was taken: %v\n%s", err, out)
	}
	if out, err := run("mod", "verify"); err != nil || !strings.Contains(out, "all modules verified") {
		t.Fatalf("go mod verify, which does not read go.sum: %v\n%s", err, out)
	}
}

// release/build.sh exports and checks the commit with release/export.sh, and
// builds nothing before it.
func TestTheBuildBuildsFromTheCheckedExport(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	call := strings.Index(script, "\nsh release/export.sh \"$commit\" \"$tmp/src\"\ncd \"$tmp/src\"\n")
	if call < 0 {
		t.Fatal("release/build.sh does not run release/export.sh into $tmp/src and build there")
	}
	for _, step := range []string{"npm ci", "go build", "git -c", "git archive", "archive --format"} {
		if i := strings.Index(script, step); i >= 0 && i < call {
			t.Errorf("release/build.sh runs %q before the export's check", step)
		}
	}
	if strings.Contains(script, "archive --format") {
		t.Error("release/build.sh exports the commit itself")
	}
}
