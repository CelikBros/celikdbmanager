package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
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
	"testing"
	"time"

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

// release builds the real program for linux/amd64 the way release/build.sh
// does, packs it with the files a release holds, and writes its manifest.
func release(t *testing.T, ldVersion string) (dir, archive, manPath string, m manifest.Manifest) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the program")
	}
	const version, commit = "v0.1.0", "0123456789abcdef0123456789abcdef01234567"
	dir = t.TempDir()
	stage := filepath.Join(dir, rootName(version, "linux", "amd64"))
	files := map[string]string{
		"LICENSE": "licence text",
		"RELEASE": releaseFile(version, commit, "linux", "amd64"),
	}
	// The repository's own units, as release/build.sh copies them.
	for _, u := range linuxUnits {
		data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(u)))
		if err != nil {
			t.Fatal(err)
		}
		files[u] = string(data)
	}
	writeTree(t, stage, files, time.Now())
	ldflags := "-ldflags=-w"
	if ldVersion != "" {
		ldflags += " -X " + versionVar + "=" + ldVersion
	}
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false",
		ldflags, "-o", filepath.Join(stage, "celikdbmanager"), "../../../cmd/celikdbmanager")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	data, err := packDir(stage, time.Unix(1764900000, 0), []string{"celikdbmanager"})
	if err != nil {
		t.Fatal(err)
	}
	archive = filepath.Join(dir, manifest.ArchiveName(version, "linux", "amd64"))
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}
	m, text, err := describe(archive, version, commit, "linux", "amd64")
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

func TestManifestRefusesAProgramWithoutTheVersionStamp(t *testing.T) {
	if _, _, manPath, _ := release(t, ""); manPath != "" {
		t.Fatal("a program built without the stamp was described as v0.1.0")
	}
}

// The owner's path: make the key, sign, and the carrier's check says yes;
// what must be refused is refused.
func TestKeygenSignVerify(t *testing.T) {
	dir, archive, manPath, m := release(t, "0.1.0")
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
