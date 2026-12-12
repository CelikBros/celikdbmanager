package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/release/layout"
	"github.com/CelikBros/celikdbmanager/release/manifest"
)

const version, commit = "v0.1.0", "0123456789abcdef0123456789abcdef01234567"

// archive packs files (name under the top folder: content; a name ending in
// "/" is a folder) as a release archive, every file 0644 but the program.
func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	root := layout.Root(version, "linux", "amd64")
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: root + "/", Typeflag: tar.TypeDir, Mode: 0o755})
	for _, n := range names {
		hdr := &tar.Header{Name: root + "/" + n, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[n]))}
		if strings.HasSuffix(n, "/") {
			hdr.Typeflag, hdr.Mode, hdr.Size = tar.TypeDir, 0o755, 0
		}
		if n == layout.ProgramName("linux") {
			hdr.Mode = 0o755
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(files[n]))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func releaseFiles() map[string]string {
	f := map[string]string{
		"celikdbmanager":      "a program",
		"LICENSE":             "licence",
		"THIRD-PARTY-NOTICES": "notices",
		"RELEASE":             layout.ReleaseFile(version, commit, "linux", "amd64"),
		"screens/":            "",
		"screens/index.html":  "<!doctype html>",
		"systemd/":            "",
	}
	for _, u := range layout.LinuxUnits {
		f[u] = "[Unit]\n"
	}
	return f
}

// signed writes the archive with its signed manifest and the public key,
// and runs the carrier's check on them.
func signed(t *testing.T, data []byte) (manifest.Manifest, error) {
	t.Helper()
	dir := t.TempDir()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	m := manifest.Manifest{Version: version, Commit: commit, OS: "linux", Arch: "amd64",
		Archive: manifest.ArchiveName(version, "linux", "amd64"), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	text, err := m.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	pubPEM, _ := manifest.EncodePublicKey(pub)
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	return verify(write("k.pem", pubPEM), write("m", text), write("m.sig", ed25519.Sign(priv, text)), write(m.Archive, data),
		manifest.Expect{Version: version, OS: "linux", Arch: "amd64"})
}

// A validly signed archive that does not hold a release is refused: what
// the archive check refuses, the carrier's check refuses too.
func TestASignedArchiveMustHoldARelease(t *testing.T) {
	if _, err := signed(t, archive(t, releaseFiles())); err != nil {
		t.Fatalf("a whole release: %v", err)
	}
	for _, c := range []struct {
		name   string
		change func(map[string]string)
		want   string
	}{
		{"no screens/index.html", func(f map[string]string) { delete(f, "screens/index.html") }, "screens/index.html"},
		{"empty notices", func(f map[string]string) { f["THIRD-PARTY-NOTICES"] = "" }, "THIRD-PARTY-NOTICES"},
		{"no notices", func(f map[string]string) { delete(f, "THIRD-PARTY-NOTICES") }, "THIRD-PARTY-NOTICES"},
		{"a hidden file in the screens", func(f map[string]string) { f["screens/.gitkeep"] = "" }, "begins with a dot"},
		{"no unit", func(f map[string]string) { delete(f, layout.LinuxUnits[0]) }, layout.LinuxUnits[0]},
		// The carrier's check does not compare the screens with what the
		// program embeds: the archive check alone holds their folders.
		{"a screens folder without its folder", func(f map[string]string) { f["screens/other/deep/"] = "" }, `screens/other/deep" before (or without) the folder it is in`},
		{"a file the release does not name", func(f map[string]string) { f["install.sh"] = "#!/bin/sh" }, "which the release does not name"},
	} {
		files := releaseFiles()
		c.change(files)
		_, err := signed(t, archive(t, files))
		if err == nil || !strings.Contains(err.Error(), "does not hold a release") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// The names under screens/ that a file system reads as another name, or does
// not take, are refused by the carrier's check as by the archive check: a
// short name, device names, the characters Windows does not take, control
// characters and line ends, and one name composed and decomposed.
func TestTheCarrierRefusesTheScreensNamesOutsideTheList(t *testing.T) {
	for _, name := range []string{
		"screens/INDEX~1.HTM", "screens/NUL", "screens/CON", "screens/nul.js", "screens/com1.txt", "screens/LPT9",
		"screens/a*b.js", "screens/a?b.js", "screens/a<b.js", "screens/a>b.js", "screens/a|b.js", `screens/a"b.js`,
		"screens/a\x01b.js", "screens/a\nb.js", "screens/a\rb.js", "screens/caf\u00e9.js", "screens/cafe\u0301.js",
	} {
		files := releaseFiles()
		files[name] = "x"
		_, err := signed(t, archive(t, files))
		if err == nil || !strings.Contains(err.Error(), "does not hold a release") || !strings.Contains(err.Error(), "the screens hold") {
			t.Errorf("%q: %v", name, err)
		}
	}
	// The screens' build's own names are taken.
	files := releaseFiles()
	files["screens/assets/"] = ""
	files["screens/assets/index-tG9_Jp5F.js"] = "x"
	files["screens/favicon.svg"] = "x"
	if _, err := signed(t, archive(t, files)); err != nil {
		t.Fatalf("the build's names: %v", err)
	}
}
