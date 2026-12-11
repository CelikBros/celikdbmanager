package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"debug/buildinfo"
	"debug/elf"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/release/layout"
	"github.com/CelikBros/celikdbmanager/release/manifest"
)

// The version stamp (-X) takes effect on a variable only; on a constant the
// linker ignores it without a word.
func TestTheVersionIsAVariable(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "../../../internal/product/product.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok {
				for _, name := range vs.Names {
					if name.Name == "Version" {
						if gen.Tok != token.VAR {
							t.Fatal("product.Version is a constant; the release build cannot stamp it")
						}
						return
					}
				}
			}
		}
	}
	t.Fatal("product.Version was not found")
}

func writeTree(t *testing.T, dir string, files map[string]string, mtime time.Time) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, mtime, mtime)
	}
}

// The same names and contents give the same bytes, whatever the folder's
// place, the files' times and modes and the order they were made in.
func TestPackDependsOnNamesAndContentsOnly(t *testing.T) {
	files := map[string]string{"prog": "#!", "LICENSE": "text", "sub/b": "b", "sub/a": "a"}
	one := filepath.Join(t.TempDir(), "x", "pkg-1")
	two := filepath.Join(t.TempDir(), "elsewhere", "deeper", "pkg-1")
	writeTree(t, one, files, time.Unix(1, 0))
	writeTree(t, two, files, time.Now())
	when := time.Unix(1764900000, 0)
	a, err := packDir(one, when, []string{"prog"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := packDir(two, when, []string{"prog"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("two packs of the same files differ")
	}
	gz, err := gzip.NewReader(bytes.NewReader(a))
	if err != nil {
		t.Fatal(err)
	}
	if gz.Name != "" || !gz.ModTime.IsZero() {
		t.Fatalf("the gzip header carries %q %v", gz.Name, gz.ModTime)
	}
	tr := tar.NewReader(gz)
	var got []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" || !h.ModTime.Equal(when) || len(h.PAXRecords) != 0 {
			t.Fatalf("%s: %+v", h.Name, h)
		}
		got = append(got, fmt.Sprintf("%s %o", h.Name, h.Mode))
	}
	want := []string{"pkg-1/ 755", "pkg-1/LICENSE 644", "pkg-1/prog 755", "pkg-1/sub/ 755", "pkg-1/sub/a 644", "pkg-1/sub/b 644"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("entries:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := packDir(one, when, []string{"missing"}); err == nil {
		t.Fatal("a named program that is not there was not noticed")
	}
}

func TestPackRefusesALink(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pkg")
	writeTree(t, dir, map[string]string{"a": "a"}, time.Now())
	if err := os.Symlink("a", filepath.Join(dir, "b")); err != nil {
		t.Skip("links cannot be made here:", err)
	}
	if _, err := packDir(dir, time.Unix(0, 0), nil); err == nil {
		t.Fatal("a link was packed")
	}
}

const testVersion, testCommit = "v0.1.0", "0123456789abcdef0123456789abcdef01234567"

// testScreens stand in for the screens' build: the program is built with
// them in place of internal/webui/dist (and without its placeholder) through
// the go command's overlay, which makes "a build ... run as if the disk file
// path exists with the contents given by the backing file paths, or as if
// the disk file path does not exist if its backing file path is empty" (go
// help build, -overlay); the repository's folder is not touched.
var testScreens = map[string]string{
	"index.html":    "<!doctype html><title>screens</title>\n",
	"assets/app.js": "console.log(1)\n",
	"look.js":       "/* look */\n",
}

var built = struct {
	sync.Mutex
	dir      string
	programs map[string]string
}{programs: map[string]string{}}

func TestMain(m *testing.M) {
	code := m.Run()
	if built.dir != "" {
		os.RemoveAll(built.dir)
	}
	os.Exit(code)
}

// buildProgram builds the real program for linux/amd64 the way
// release/build.sh does, with the test screens embedded, once for each
// version stamp; it returns the program's path.
func buildProgram(t *testing.T, ldVersion string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the program")
	}
	built.Lock()
	defer built.Unlock()
	if p, ok := built.programs[ldVersion]; ok {
		return p
	}
	if built.dir == "" {
		dir, err := os.MkdirTemp("", "release-tool-test-")
		if err != nil {
			t.Fatal(err)
		}
		built.dir = dir
		dist, err := filepath.Abs(filepath.Join("..", "..", "..", "internal", "webui", "dist"))
		if err != nil {
			t.Fatal(err)
		}
		overlay := map[string]map[string]string{"Replace": {filepath.Join(dist, ".gitkeep"): ""}}
		// A working tree may hold a build of the screens in that folder (git
		// ignores it): every file that is there is hidden from the build, so
		// that the program embeds the test screens and nothing else.
		err = filepath.WalkDir(dist, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				overlay["Replace"][p] = ""
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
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
		data, _ := json.Marshal(overlay)
		if err := os.WriteFile(filepath.Join(dir, "overlay.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(built.dir, fmt.Sprintf("program-%d", len(built.programs)))
	ldflags := "-ldflags=-w"
	if ldVersion != "" {
		ldflags += " -X " + versionVar + "=" + ldVersion
	}
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-overlay", filepath.Join(built.dir, "overlay.json"),
		ldflags, "-o", out, "../../../cmd/celikdbmanager")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	built.programs[ldVersion] = out
	return out
}

// stageRelease lays out the folder release/build.sh packs: the program, the
// licence, the RELEASE file, the repository's own units, the screens the
// program embeds, and notices made by the notices step (the screens'
// packages a stand-in, fakeWeb). It returns the folder.
func stageRelease(t *testing.T, ldVersion string) string {
	t.Helper()
	program := buildProgram(t, ldVersion)
	stage := filepath.Join(t.TempDir(), layout.Root(testVersion, "linux", "amd64"))
	files := map[string]string{
		"LICENSE": "licence text",
		"RELEASE": layout.ReleaseFile(testVersion, testCommit, "linux", "amd64"),
	}
	for _, u := range layout.LinuxUnits {
		data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(u)))
		if err != nil {
			t.Fatal(err)
		}
		files[u] = string(data)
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
	data, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "celikdbmanager"), data, 0o700); err != nil {
		t.Fatal(err)
	}
	return stage
}

// packStage packs a staged folder as the archive of the test release and
// describes it as the manifest step does: the manifest text, or the reason
// the archive is refused.
func packStage(t *testing.T, stage string) (archive string, m manifest.Manifest, text []byte, err error) {
	t.Helper()
	data, err := packDir(stage, time.Unix(1764900000, 0), []string{"celikdbmanager"})
	if err != nil {
		t.Fatal(err)
	}
	archive = filepath.Join(filepath.Dir(stage), manifest.ArchiveName(testVersion, "linux", "amd64"))
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}
	m, text, err = describe(archive, testVersion, testCommit, "linux", "amd64")
	return archive, m, text, err
}

// release builds, stages and packs the release and writes its manifest;
// manPath is "" when the manifest step refused the archive.
func release(t *testing.T, ldVersion string) (dir, archive, manPath string, m manifest.Manifest) {
	t.Helper()
	stage := stageRelease(t, ldVersion)
	dir = filepath.Dir(stage)
	archive, m, text, err := packStage(t, stage)
	if err != nil {
		if ldVersion == "0.1.0" {
			t.Fatalf("the release was not described: %v", err)
		}
		t.Logf("refused: %v", err)
		return dir, archive, "", m
	}
	manPath = manifestPath(archive)
	if err := os.WriteFile(manPath, text, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, archive, manPath, m
}

// rebuildGives makes sign's build of the commit (rebuild) give copies of
// archive and the manifest at manPath, as they are now, for the rest of the
// test: the build of the commit the test's program stands for.
func rebuildGives(t *testing.T, archive, manPath string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	for _, p := range []string{archive, manPath} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(p)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := rebuild
	rebuild = func(version, commit string) (string, func(), error) { return dir, func() {}, nil }
	t.Cleanup(func() { rebuild = old })
	return dir
}

// goEnv is the toolchain's GOROOT and the module cache, as release/build.sh
// passes them to the notices step.
func goEnv(t *testing.T) (goroot, modcache string) {
	t.Helper()
	out, err := exec.Command("go", "env", "GOROOT", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")), "\n")
	if len(lines) != 2 {
		t.Fatalf("go env: %q", out)
	}
	return lines[0], lines[1]
}

func TestManifestRefusesAProgramWithoutTheVersionStamp(t *testing.T) {
	if _, _, manPath, _ := release(t, ""); manPath != "" {
		t.Fatal("a program built without the stamp was described as v0.1.0")
	}
}

// The owner's path: make the key, sign, and the carrier's check says yes;
// what must be refused is refused.
func TestKeygenSignVerify(t *testing.T) {
	dir, archive, manPath, m := release(t, "0.1.0")
	rebuildGives(t, archive, manPath)
	keys := filepath.Join(dir, "keys")
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	priv, pub := filepath.Join(keys, "signing.pem"), filepath.Join(keys, "signing.pub.pem")
	if err := keygen([]string{"-private", priv, "-public", pub}); err != nil {
		t.Fatal(err)
	}
	if err := keygen([]string{"-private", priv, "-public", pub + "2"}); err == nil {
		t.Fatal("keygen replaced a private key file")
	}

	// Another key pair: its private half does not belong to the published key.
	otherPriv, otherPub := filepath.Join(keys, "other.pem"), filepath.Join(keys, "other.pub.pem")
	if err := keygen([]string{"-private", otherPriv, "-public", otherPub}); err != nil {
		t.Fatal(err)
	}
	if err := sign([]string{"-key", otherPriv, "-public-key", pub, manPath, archive}); err == nil ||
		!strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("a key of another pair: %v", err)
	}

	if err := sign([]string{"-key", priv, "-public-key", pub, manPath, archive}); err != nil {
		t.Fatal(err)
	}
	if err := sign([]string{"-key", priv, "-public-key", pub, manPath, archive}); err == nil {
		t.Fatal("a signature was replaced")
	}
	text, _ := os.ReadFile(manPath)
	sig, _ := os.ReadFile(manPath + ".sig")
	pubPEM, _ := os.ReadFile(pub)
	f, _ := os.Open(archive)
	defer f.Close()
	got, err := manifest.Verify(text, sig, pubPEM, filepath.Base(archive), f, manifest.Expect{Version: "v0.1.0", OS: "linux", Arch: "amd64", Commit: m.Commit})
	if err != nil || got != m {
		t.Fatalf("verify: %+v %v", got, err)
	}
	if len(sig) != ed25519.SignatureSize {
		t.Fatalf("signature of %d bytes", len(sig))
	}
}

func TestSignRefusesAChangedArchive(t *testing.T) {
	dir, archive, manPath, _ := release(t, "0.1.0")
	rebuildGives(t, archive, manPath)
	priv, pub := filepath.Join(dir, "k.pem"), filepath.Join(dir, "k.pub.pem")
	if err := keygen([]string{"-private", priv, "-public", pub}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(archive)
	if err := os.WriteFile(archive, append(data, 0), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := sign([]string{"-key", priv, "-public-key", pub, manPath, archive}); err == nil {
		t.Fatal("an archive changed after its manifest was signed")
	}
}

// A key file other accounts can read is refused: on Unix a mode that grants
// the group or others anything; on Windows a file that took over its
// folder's access list (in the temporary folder: the Administrators group
// and SYSTEM besides the account) or one that names another account.
func TestSignRefusesAKeyFileOthersCanRead(t *testing.T) {
	dir := t.TempDir()
	priv, pub := filepath.Join(dir, "k.pem"), filepath.Join(dir, "k.pub.pem")
	if err := keygen([]string{"-private", priv, "-public", pub}); err != nil {
		t.Fatal(err)
	}
	if err := checkKeyFile(priv); err != nil {
		t.Fatalf("the file keygen made is refused: %v", err)
	}
	data, err := os.ReadFile(priv)
	if err != nil {
		t.Fatal(err)
	}
	loose := filepath.Join(dir, "loose.pem")
	if err := os.WriteFile(loose, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(loose, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkKeyFile(loose); err == nil {
		t.Fatal("a key file other accounts can read was accepted")
	} else {
		t.Logf("refused as it should be: %v", err)
	}
	if _, err := loadPrivateKey(loose); err == nil {
		t.Fatal("a key was read from a file other accounts can read")
	}
	if strings.Contains(func() string { _, err := loadPrivateKey(loose); return err.Error() }(), "PRIVATE KEY-----") {
		t.Fatal("the error carries the key file's content")
	}
	link := filepath.Join(dir, "link.pem")
	if os.Symlink(priv, link) == nil {
		if err := checkKeyFile(link); err == nil {
			t.Fatal("a link to the key file was followed")
		}
	}
}

// The program's embedded screens are read from the program itself: exactly
// the files the build embedded, with their bytes, and their folders.
func TestTheEmbeddedScreensAreReadFromTheProgram(t *testing.T) {
	program := buildProgram(t, "0.1.0")
	f, err := elf.Open(program)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	files, dirs, err := embeddedScreens(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(testScreens) {
		t.Fatalf("embedded %v", keys(files))
	}
	for name, content := range testScreens {
		if string(files[name]) != content {
			t.Fatalf("embedded %s: %q", name, files[name])
		}
	}
	if strings.Join(keys(dirs), "|") != "|assets" {
		t.Fatalf("embedded folders %q", keys(dirs))
	}
}

// The archive's screens must be what the program embeds: a byte changed, a
// file more or less, or a folder more is refused.
func TestTheArchiveScreensAreWhatTheProgramEmbeds(t *testing.T) {
	cases := []struct {
		name   string
		change func(screens string) error
		want   string
	}{
		{"a byte changed", func(s string) error {
			return os.WriteFile(filepath.Join(s, "assets", "app.js"), []byte("console.log(2)\n"), 0o600)
		}, `file "assets/app.js" under screens/ differs`},
		{"a file more", func(s string) error {
			return os.WriteFile(filepath.Join(s, "assets", "app.js.map"), []byte("{}"), 0o600)
		}, `the archive holds "assets/app.js.map", the program does not embed it`},
		{"a file less", func(s string) error { return os.Remove(filepath.Join(s, "look.js")) }, `the program embeds "look.js", the archive lacks it`},
		{"a folder more", func(s string) error { return os.Mkdir(filepath.Join(s, "more"), 0o700) }, `the archive holds "more"`},
	}
	for _, c := range cases {
		stage := stageRelease(t, "0.1.0")
		if err := c.change(filepath.Join(stage, "screens")); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := packStage(t, stage); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (want %q)", c.name, err, c.want)
		}
	}
}

// The archive's notices must name every module the program links.
func TestTheArchiveNoticesNameEveryLinkedModule(t *testing.T) {
	stage := stageRelease(t, "0.1.0")
	p := filepath.Join(stage, "THIRD-PARTY-NOTICES")
	text, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	bi, err := buildinfo.ReadFile(filepath.Join(stage, "celikdbmanager"))
	if err != nil {
		t.Fatal(err)
	}
	last := bi.Deps[len(bi.Deps)-1]
	head := "\nGo module: " + last.Path + "\nVersion: " + last.Version + "\n"
	if !bytes.Contains(text, []byte(head)) {
		t.Fatalf("the notices made lack %q", head)
	}
	older := bytes.Replace(text, []byte(head), []byte("\nGo module: "+last.Path+"\nVersion: v0.0.1\n"), 1)
	if err := os.WriteFile(p, older, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := packStage(t, stage); err == nil || !strings.Contains(err.Error(), "does not name the module "+last.Path+" "+last.Version) {
		t.Fatalf("notices with another version of %s: %v", last.Path, err)
	}
}
