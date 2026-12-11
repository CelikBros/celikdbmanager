package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/release/layout"
)

// fakeBuildScript stands in for release/build.sh in a repository a test
// makes: it writes what it was given into $CDM_TEST_SEEN (the version, the
// temporary folder, whether it runs at the repository's top, then the
// temporary folder under its other names, the build cache and GOCACHEPROG),
// touches $CDM_TEST_RAN when it is set, fails when
// $CDM_TEST_FAIL is set, and otherwise copies the files of $CDM_TEST_REBUILT
// into its output folder, as the build of the commit.
const fakeBuildScript = `#!/bin/sh
set -eu
if [ -n "${CDM_TEST_SEEN:-}" ]; then
	top=no
	[ -f release/build.sh ] && top=yes
	printf '%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n' "$1" "${TMPDIR:-}" "$top" "${TMP:-}" "${TEMP:-}" "${GOTMPDIR:-}" "${GOCACHE:-}" "${GOCACHEPROG:-}" >"$CDM_TEST_SEEN"
fi
[ -z "${CDM_TEST_RAN:-}" ] || : >"$CDM_TEST_RAN"
[ -z "${CDM_TEST_FAIL:-}" ] || exit 1
mkdir -p "$2"
cp "$CDM_TEST_REBUILT"/* "$2"/
`

// signRepository makes a git repository whose release/build.sh is
// fakeBuildScript, beside the other files that steer the build
// (steeringFiles), with one commit tagged testVersion, and returns its folder
// and the commit. Its git commands read no settings of this computer's.
func signRepository(t *testing.T) (root, head string) {
	root, head, _ = signRepositoryGit(t)
	return root, head
}

// signRepositoryGit is signRepository, and returns as well a function that
// runs git in the repository as it was made.
func signRepositoryGit(t *testing.T) (root, head string, git func(args ...string) string) {
	t.Helper()
	for _, tool := range []string{"git", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not found: %v", tool, err)
		}
	}
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "release"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "release", "build.sh"), []byte(fakeBuildScript), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"release/export.sh": "#!/bin/sh\nexit 1\n", "release/toolchain": "node v0\n", "go.mod": "module example.test/x\n"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	git = func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+empty,
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "a release")
	git("tag", testVersion)
	return root, git("rev-parse", "HEAD"), git
}

// packAtCommit stages program as release/build.sh does, for the commit
// given, packs it and describes it as the manifest step does; it writes the
// manifest beside the archive and returns the archive's path.
func packAtCommit(t *testing.T, program, commit string) (archive, manPath string) {
	t.Helper()
	stage := filepath.Join(t.TempDir(), layout.Root(testVersion, "linux", "amd64"))
	files := map[string]string{
		"LICENSE": "licence text",
		"RELEASE": layout.ReleaseFile(testVersion, commit, "linux", "amd64"),
	}
	for _, u := range layout.LinuxUnits {
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(u)))
		if err != nil {
			t.Fatal(err)
		}
		files[u] = string(b)
	}
	for name, content := range testScreens {
		files["screens/"+name] = content
	}
	web, account := fakeWeb(t, "node_modules/fakelib/index.js")
	goroot, modcache := goEnv(t)
	notices, err := makeNotices(program, goroot, modcache, web, account)
	if err != nil {
		t.Fatal(err)
	}
	files["THIRD-PARTY-NOTICES"] = string(notices)
	writeTree(t, stage, files, time.Now())
	bin, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "celikdbmanager"), bin, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := packDir(stage, time.Unix(1764900000, 0), []string{"celikdbmanager"})
	if err != nil {
		t.Fatal(err)
	}
	archive = filepath.Join(filepath.Dir(stage), filepath.Base(stage)+".tar.gz")
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, text, err := describe(archive, testVersion, commit, "linux", "amd64")
	if err != nil {
		t.Fatalf("the manifest step refused it: %v", err)
	}
	manPath = manifestPath(archive)
	if err := os.WriteFile(manPath, text, 0o644); err != nil {
		t.Fatal(err)
	}
	return archive, manPath
}

// A program built with source no commit holds (one more file, added through
// the build's overlay) passes the archive check: it says of itself what the
// commit's program says. sign refuses it, because a build of the commit in
// the repository it runs in gives another archive; the commit's own archive
// it signs.
func TestSignRefusesAProgramBuiltFromSourceNoCommitHolds(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the program")
	}
	const marker = "code that no commit holds"
	dir := t.TempDir()
	dist, err := filepath.Abs(filepath.Join("..", "..", "..", "internal", "webui", "dist"))
	if err != nil {
		t.Fatal(err)
	}
	mainDir, err := filepath.Abs(filepath.Join("..", "..", "..", "cmd", "celikdbmanager"))
	if err != nil {
		t.Fatal(err)
	}
	overlay := map[string]map[string]string{"Replace": {filepath.Join(dist, ".gitkeep"): ""}}
	_ = filepath.WalkDir(dist, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			overlay["Replace"][p] = ""
		}
		return err
	})
	for name, content := range testScreens {
		backing := filepath.Join(dir, "screens", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(backing), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(backing, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		overlay["Replace"][filepath.Join(dist, filepath.FromSlash(name))] = backing
	}
	extra := filepath.Join(dir, "extra.go")
	src := "package main\n\nimport \"os\"\n\nvar extraMarker = \"" + marker + "\"\n\n" +
		"func init() {\n\tif len(os.Args) > 999 {\n\t\tprintln(extraMarker)\n\t}\n}\n"
	if err := os.WriteFile(extra, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	overlay["Replace"][filepath.Join(mainDir, "zz_extra.go")] = extra
	data, _ := json.Marshal(overlay)
	if err := os.WriteFile(filepath.Join(dir, "overlay.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "program")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-overlay", filepath.Join(dir, "overlay.json"),
		"-ldflags=-w -X "+versionVar+"=0.1.0", "-o", other, "../../../cmd/celikdbmanager")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if bin, err := os.ReadFile(other); err != nil || !bytes.Contains(bin, []byte(marker)) {
		t.Fatalf("the extra source did not reach the program: %v", err)
	}

	root, head := signRepository(t)
	// The build of the commit gives the commit's own program.
	honest, honestManifest := packAtCommit(t, buildProgram(t, "0.1.0"), head)
	rebuilt := t.TempDir()
	for _, p := range []string{honest, honestManifest} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rebuilt, filepath.Base(p)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CDM_TEST_REBUILT", filepath.ToSlash(rebuilt))
	archive, manPath := packAtCommit(t, other, head)

	keys := t.TempDir()
	priv, pub := filepath.Join(keys, "k.pem"), filepath.Join(keys, "k.pub.pem")
	if err := keygen([]string{"-private", priv, "-public", pub}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	err = sign([]string{"-key", priv, "-public-key", pub, manPath, archive})
	if err == nil {
		t.Fatalf("sign took a program that holds %q, which no commit holds", marker)
	}
	if !strings.Contains(err.Error(), "is not what a build of commit "+head+" gives") {
		t.Fatalf("refused for another reason: %v", err)
	}
	if _, err := os.Lstat(manPath + ".sig"); err == nil {
		t.Fatal("a signature was written")
	}
	t.Logf("refused: %v", err)
	if err := sign([]string{"-key", priv, "-public-key", pub, honestManifest, honest}); err != nil {
		t.Fatalf("the commit's own archive: %v", err)
	}
}
