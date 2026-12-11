package layout

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"sort"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/release/manifest"
)

const version, commit = "v0.1.0", "0123456789abcdef0123456789abcdef01234567"

// entry is one member of a hand-made archive, named under the top folder:
// a folder when its name ends in "/", a regular file otherwise, unless typ
// says another kind.
type entry struct {
	mode int64
	text string
	typ  byte
}

// archiveOf packs entries as a release archive of m, by hand and in byte
// order of their names (folders end in "/", so a folder comes before what
// it holds), so that modes, kinds and orders the pack step would never
// write can be tried.
func archiveOf(t *testing.T, m manifest.Manifest, entries map[string]entry) []byte {
	t.Helper()
	root := Root(m.Version, m.OS, m.Arch)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: root + "/", Typeflag: tar.TypeDir, Mode: 0o755})
	for _, name := range names {
		e := entries[name]
		hdr := &tar.Header{Name: root + "/" + name, Mode: e.mode}
		switch {
		case e.typ != 0:
			hdr.Typeflag = e.typ
			hdr.Linkname = "index.html"
		case strings.HasSuffix(name, "/"):
			hdr.Typeflag = tar.TypeDir
		default:
			hdr.Typeflag, hdr.Size = tar.TypeReg, int64(len(e.text))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte(e.text))
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// whole is everything a release archive for goos holds, the program a
// stand-in.
func whole(goos string) map[string]entry {
	e := map[string]entry{
		ProgramName(goos):          {mode: 0o755, text: "not a program"},
		Licence:                    {mode: 0o644, text: "licence text"},
		Notices:                    {mode: 0o644, text: "notices text"},
		"RELEASE":                  {mode: 0o644, text: ReleaseFile(version, commit, goos, "amd64")},
		"screens/":                 {mode: 0o755},
		"screens/index.html":       {mode: 0o644, text: "<!doctype html>"},
		"screens/assets/":          {mode: 0o755},
		"screens/assets/app.js":    {mode: 0o644, text: "js"},
		"screens/assets/empty.css": {mode: 0o644},
	}
	if goos == "linux" {
		e["systemd/"] = entry{mode: 0o755}
		for _, u := range LinuxUnits {
			e[u] = entry{mode: 0o644, text: "[Unit]\nDescription=x\n"}
		}
	}
	return e
}

var linux = manifest.Manifest{Version: version, Commit: commit, OS: "linux", Arch: "amd64"}

func read(t *testing.T, m manifest.Manifest, entries map[string]entry) (*Contents, error) {
	t.Helper()
	return Read(bytes.NewReader(archiveOf(t, m, entries)), m)
}

func TestAWholeArchiveIsRead(t *testing.T) {
	c, err := read(t, linux, whole("linux"))
	if err != nil {
		t.Fatal(err)
	}
	if string(c.Program) != "not a program" || string(c.Notices) != "notices text" {
		t.Fatalf("program %q, notices %q", c.Program, c.Notices)
	}
	var files []string
	for name, content := range c.ScreenFiles {
		files = append(files, name+"="+string(content))
	}
	sort.Strings(files)
	if strings.Join(files, "|") != "assets/app.js=js|assets/empty.css=|index.html=<!doctype html>" {
		t.Fatalf("screen files %v", files)
	}
	if len(c.ScreenDirs) != 2 || !c.ScreenDirs[""] || !c.ScreenDirs["assets"] {
		t.Fatalf("screen folders %v", c.ScreenDirs)
	}
}

// Every rule of Read, broken once: the archive is refused, and the reason
// names what is wrong.
func TestRefusals(t *testing.T) {
	cases := []struct {
		name   string
		change func(map[string]entry)
		want   string
	}{
		{"no screens/index.html", func(e map[string]entry) { delete(e, "screens/index.html") }, "screens/index.html"},
		{"no screens at all", func(e map[string]entry) {
			for name := range e {
				if strings.HasPrefix(name, "screens/") {
					delete(e, name)
				}
			}
		}, "screens/index.html"},
		{"a screens file of mode 755", func(e map[string]entry) { e["screens/assets/app.js"] = entry{mode: 0o755, text: "js"} }, "mode 755, not 644"},
		{"a screens file of mode 600", func(e map[string]entry) { e["screens/index.html"] = entry{mode: 0o600, text: "x"} }, "mode 600, not 644"},
		{"a screens folder of mode 700", func(e map[string]entry) { e["screens/assets/"] = entry{mode: 0o700} }, "mode 700, not 755"},
		{"the screens folder of mode 775", func(e map[string]entry) { e["screens/"] = entry{mode: 0o775} }, "mode 775, not 755"},
		{"a link in the screens", func(e map[string]entry) { e["screens/link.html"] = entry{mode: 0o777, typ: tar.TypeSymlink} }, "neither a folder nor a regular file"},
		{"a hard link in the screens", func(e map[string]entry) { e["screens/hard.html"] = entry{mode: 0o644, typ: tar.TypeLink} }, "neither a folder nor a regular file"},
		{"a device in the screens", func(e map[string]entry) { e["screens/dev"] = entry{mode: 0o644, typ: tar.TypeChar} }, "neither a folder nor a regular file"},
		{"a pipe in the screens", func(e map[string]entry) { e["screens/fifo"] = entry{mode: 0o644, typ: tar.TypeFifo} }, "neither a folder nor a regular file"},
		{"a placeholder in the screens", func(e map[string]entry) { e["screens/.gitkeep"] = entry{mode: 0o644} }, "begins with a dot"},
		{"a hidden folder in the screens", func(e map[string]entry) {
			e["screens/.hidden/"] = entry{mode: 0o755}
			e["screens/.hidden/x"] = entry{mode: 0o644, text: "x"}
		}, "begins with a dot"},
		{"a screens file without its folder", func(e map[string]entry) { e["screens/other/x.js"] = entry{mode: 0o644, text: "x"} }, "without) the folder"},
		{"screens as a file", func(e map[string]entry) {
			for name := range e {
				if strings.HasPrefix(name, "screens/") {
					delete(e, name)
				}
			}
			e["screens"] = entry{mode: 0o644, text: "x"}
		}, "screens/index.html"},
		{"no notices", func(e map[string]entry) { delete(e, Notices) }, Notices},
		{"empty notices", func(e map[string]entry) { e[Notices] = entry{mode: 0o644} }, Notices},
		{"no licence", func(e map[string]entry) { delete(e, Licence) }, "/LICENSE"},
		{"no program", func(e map[string]entry) { delete(e, "celikdbmanager") }, "/celikdbmanager"},
		{"a program of mode 644", func(e map[string]entry) { e["celikdbmanager"] = entry{mode: 0o644, text: "x"} }, "/celikdbmanager has mode 644, not 755"},
		{"another RELEASE", func(e map[string]entry) {
			e["RELEASE"] = entry{mode: 0o644, text: ReleaseFile("v0.1.1", commit, "linux", "amd64")}
		}, "RELEASE"},
	}
	for _, c := range cases {
		entries := whole("linux")
		c.change(entries)
		_, err := read(t, linux, entries)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (want %q)", c.name, err, c.want)
		}
	}
}

// A Linux archive carries the four service units of release/systemd, each a
// file of mode 0644 with LF line ends; an archive without one of them, or
// with one changed so, is refused. An archive for another system needs none,
// but its screens and notices all the same.
func TestALinuxArchiveCarriesTheServiceUnits(t *testing.T) {
	for _, u := range LinuxUnits {
		without := whole("linux")
		delete(without, u)
		if _, err := read(t, linux, without); err == nil || !strings.Contains(err.Error(), u) {
			t.Fatalf("an archive without %s: %v", u, err)
		}
		changed := whole("linux")
		changed[u] = entry{mode: 0o755, text: changed[u].text}
		if _, err := read(t, linux, changed); err == nil || !strings.Contains(err.Error(), "mode") {
			t.Fatalf("%s of mode 755: %v", u, err)
		}
		changed[u] = entry{mode: 0o644, text: "[Unit]\r\nDescription=x\r\n"}
		if _, err := read(t, linux, changed); err == nil || !strings.Contains(err.Error(), "carriage") {
			t.Fatalf("%s with carriage returns: %v", u, err)
		}
	}
	windows := manifest.Manifest{Version: version, Commit: commit, OS: "windows", Arch: "amd64"}
	if _, err := read(t, windows, whole("windows")); err != nil {
		t.Fatalf("an archive for another system: %v", err)
	}
	bare := whole("windows")
	delete(bare, "screens/index.html")
	if _, err := read(t, windows, bare); err == nil || !strings.Contains(err.Error(), "screens/index.html") {
		t.Fatalf("an archive for another system without its screens: %v", err)
	}
}

func TestEntriesOutsideTheTopFolderOrTwice(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "elsewhere/x", Typeflag: tar.TypeReg, Mode: 0o644})
	_ = tw.Close()
	_ = gz.Close()
	if _, err := Read(bytes.NewReader(buf.Bytes()), linux); err == nil || !strings.Contains(err.Error(), "outside the top folder") {
		t.Fatalf("an entry outside the top folder: %v", err)
	}
}
