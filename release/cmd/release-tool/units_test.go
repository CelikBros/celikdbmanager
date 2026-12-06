package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/release/manifest"
)

// archiveOf packs entries (name under the top folder, mode, content) as a
// release archive of m, by hand, so that modes and contents the pack step
// would never write can be tried.
func archiveOf(t *testing.T, m manifest.Manifest, entries map[string]struct {
	mode int64
	text string
}) []byte {
	t.Helper()
	root := rootName(m.Version, m.OS, m.Arch)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: root + "/", Typeflag: tar.TypeDir, Mode: 0o755})
	_ = tw.WriteHeader(&tar.Header{Name: root + "/systemd/", Typeflag: tar.TypeDir, Mode: 0o755})
	for name, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: root + "/" + name, Typeflag: tar.TypeReg, Mode: e.mode, Size: int64(len(e.text))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(e.text))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A Linux archive carries the four service units of release/systemd, each a
// file of mode 0644 with LF line ends; an archive without one of them, or
// with one changed so, is refused. An archive for another system needs none.
func TestALinuxArchiveCarriesTheServiceUnits(t *testing.T) {
	const version, commit = "v0.1.0", "0123456789abcdef0123456789abcdef01234567"
	type entry = struct {
		mode int64
		text string
	}
	whole := func(goos string) map[string]entry {
		e := map[string]entry{
			programName(goos): {0o755, "not a program"},
			"LICENSE":         {0o644, "licence text"},
			"RELEASE":         {0o644, releaseFile(version, commit, goos, "amd64")},
		}
		for _, u := range linuxUnits {
			e[u] = entry{0o644, "[Unit]\nDescription=x\n"}
		}
		return e
	}
	linux := manifest.Manifest{Version: version, Commit: commit, OS: "linux", Arch: "amd64"}

	// With the four units, the check goes on to the program.
	err := inspectArchive(archiveOf(t, linux, whole("linux")), linux)
	if err == nil || strings.Contains(err.Error(), "unit") || strings.Contains(err.Error(), "systemd/") {
		t.Fatalf("an archive with its units: %v", err)
	}
	for _, u := range linuxUnits {
		without := whole("linux")
		delete(without, u)
		if err := inspectArchive(archiveOf(t, linux, without), linux); err == nil || !strings.Contains(err.Error(), u) {
			t.Fatalf("an archive without %s: %v", u, err)
		}
		changed := whole("linux")
		changed[u] = entry{0o755, changed[u].text}
		if err := inspectArchive(archiveOf(t, linux, changed), linux); err == nil || !strings.Contains(err.Error(), "mode") {
			t.Fatalf("%s of mode 755: %v", u, err)
		}
		changed[u] = entry{0o644, "[Unit]\r\nDescription=x\r\n"}
		if err := inspectArchive(archiveOf(t, linux, changed), linux); err == nil || !strings.Contains(err.Error(), "carriage") {
			t.Fatalf("%s with carriage returns: %v", u, err)
		}
	}
	windows := manifest.Manifest{Version: version, Commit: commit, OS: "windows", Arch: "amd64"}
	bare := whole("windows")
	for _, u := range linuxUnits {
		delete(bare, u)
	}
	if err := inspectArchive(archiveOf(t, windows, bare), windows); err == nil || strings.Contains(err.Error(), "systemd/") {
		t.Fatalf("an archive for another system: %v", err)
	}
}
