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

var windows = manifest.Manifest{Version: version, Commit: commit, OS: "windows", Arch: "amd64"}

// What the release does not name is refused, whatever its mode: an extra
// program (set-user-ID or not), an extra folder, an extra unit; and what it
// names has exactly its mode. On Windows, another spelling of the program's
// name beside it (a trailing dot or space, a stream) is refused.
func TestTheArchiveCheckTakesOnlyWhatTheReleaseNames(t *testing.T) {
	for _, c := range []struct {
		name   string
		m      manifest.Manifest
		change func(map[string]entry)
		want   string
	}{
		{"a systemd folder anybody may write to", linux, func(e map[string]entry) { e["systemd/"] = entry{mode: 0o777} }, "systemd has mode 777, not 755"},
		{"a set-user-ID LICENSE writable by all", linux, func(e map[string]entry) { e["LICENSE"] = entry{mode: 0o4777, text: "licence text"} }, "LICENSE has mode 4777, not 644"},
		{"a LICENSE of mode 600", linux, func(e map[string]entry) { e["LICENSE"] = entry{mode: 0o600, text: "licence text"} }, "LICENSE has mode 600, not 644"},
		{"a RELEASE of mode 755", linux, func(e map[string]entry) {
			e["RELEASE"] = entry{mode: 0o755, text: ReleaseFile(version, commit, "linux", "amd64")}
		}, "RELEASE has mode 755, not 644"},
		{"notices of mode 664", linux, func(e map[string]entry) { e[Notices] = entry{mode: 0o664, text: "n"} }, Notices + " has mode 664, not 644"},
		{"a set-user-ID program", linux, func(e map[string]entry) { e["celikdbmanager"] = entry{mode: 0o4755, text: "x"} }, "celikdbmanager has mode 4755, not 755"},
		{"an extra set-user-ID program", linux, func(e map[string]entry) { e["install.sh"] = entry{mode: 0o4755, text: "#!/bin/sh\nid\n"} }, `the file "` + Root(version, "linux", "amd64") + `/install.sh", which the release does not name`},
		{"an extra file of an ordinary mode", linux, func(e map[string]entry) { e["NOTES"] = entry{mode: 0o644, text: "x"} }, `/NOTES", which the release does not name`},
		{"an extra folder", linux, func(e map[string]entry) { e["extra/"] = entry{mode: 0o755} }, `the folder "` + Root(version, "linux", "amd64") + `/extra", which`},
		{"an extra unit", linux, func(e map[string]entry) { e["systemd/extra.service"] = entry{mode: 0o644, text: "[Unit]\n"} }, `systemd/extra.service", which the release does not name`},
		{"the program as a folder", linux, func(e map[string]entry) {
			delete(e, "celikdbmanager")
			e["celikdbmanager/"] = entry{mode: 0o755}
		}, `the folder "` + Root(version, "linux", "amd64") + `/celikdbmanager", which`},
		{"units in an archive for Windows", windows, func(e map[string]entry) { e["systemd/"] = entry{mode: 0o755} }, `/systemd", which the release does not name`},
		{"the units without their folder", linux, func(e map[string]entry) { delete(e, "systemd/") }, "before (or without) the folder"},
		{"the program's name with a trailing dot", windows, func(e map[string]entry) { e["celikdbmanager.exe."] = entry{mode: 0o644, text: "other program"} }, "ends in a dot or a space"},
		{"the program's name with a trailing space", windows, func(e map[string]entry) { e["celikdbmanager.exe "] = entry{mode: 0o644, text: "other program"} }, "ends in a dot or a space"},
		{"the program's stream", windows, func(e map[string]entry) { e["celikdbmanager.exe::$DATA"] = entry{mode: 0o644, text: "other program"} }, "holds ':' or '\\'"},
		{"the program's name in capitals", windows, func(e map[string]entry) { e["CELIKDBMANAGER.EXE"] = entry{mode: 0o755, text: "other program"} }, `CELIKDBMANAGER.EXE", which the release does not name`},
	} {
		e := whole(c.m.OS)
		c.change(e)
		_, err := read(t, c.m, e)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (want %q)", c.name, err, c.want)
		}
	}
	// All of the first ones at once, as they came.
	e := whole("linux")
	e["systemd/"] = entry{mode: 0o777}
	e["LICENSE"] = entry{mode: 0o4777, text: "licence text"}
	e["install.sh"] = entry{mode: 0o4755, text: "#!/bin/sh\nid\n"}
	e["systemd/extra.service"] = entry{mode: 0o644, text: "[Unit]\n"}
	if _, err := read(t, linux, e); err == nil {
		t.Fatal("an extra set-user-ID program, a 0777 folder, a 4777 LICENSE and an extra unit were taken")
	}
	w := whole("windows")
	w["celikdbmanager.exe."] = entry{mode: 0o644, text: "other program"}
	w["celikdbmanager.exe::$DATA"] = entry{mode: 0o644, text: "other program"}
	w["celikdbmanager.exe "] = entry{mode: 0o644, text: "other program"}
	if _, err := read(t, windows, w); err == nil {
		t.Fatal("three other spellings of the program's name were taken beside it")
	}
}

// The name rules hold for every part of every name, the screens' too, where
// nothing else would refuse the name: each rule alone refuses its entry.
func TestEveryNameIsPlainAndOnceWhenCaseIsIgnored(t *testing.T) {
	for _, c := range []struct {
		name string
		add  map[string]entry
		want string
	}{
		{"a trailing dot", map[string]entry{"screens/app.js.": {mode: 0o644}}, `part, "app.js.", that ends in a dot or a space`},
		{"a trailing space", map[string]entry{"screens/app.js ": {mode: 0o644}}, "ends in a dot or a space"},
		{"a folder with a trailing dot", map[string]entry{"screens/assets./": {mode: 0o755}}, `part, "assets.", that ends`},
		{"a colon", map[string]entry{"screens/a:b.js": {mode: 0o644}}, `part, "a:b.js", that holds ':' or '\'`},
		{"a backslash", map[string]entry{`screens/a\b.js`: {mode: 0o644}}, `holds ':' or '\'`},
		{"a file in other case", map[string]entry{"screens/Index.html": {mode: 0o644}}, "differ only in case"},
		{"a folder in other case", map[string]entry{"screens/Assets/": {mode: 0o755}}, "differ only in case"},
		{"a file of a folder in other case", map[string]entry{"screens/ASSETS/": {mode: 0o755}, "screens/ASSETS/app.js": {mode: 0o644}}, "differ only in case"},
		// U+212A KELVIN SIGN folds to "k".
		{"a letter that folds to another", map[string]entry{"screens/k.js": {mode: 0o644}, "screens/K.js": {mode: 0o644}}, "differ only in case"},
		// U+017F LATIN SMALL LETTER LONG S is "s" when case is ignored,
		// though neither is the other's lower case.
		{"a lower-case letter that folds to another", map[string]entry{"screens/s.js": {mode: 0o644}, "screens/ſ.js": {mode: 0o644}}, "differ only in case"},
	} {
		e := whole("linux")
		for name, v := range c.add {
			e[name] = v
		}
		_, err := read(t, linux, e)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (want %q)", c.name, err, c.want)
		}
	}
	// Names that only look alike are not one.
	e := whole("linux")
	e["screens/app.js"] = entry{mode: 0o644}
	e["screens/assets/app.css"] = entry{mode: 0o644}
	e["screens/a.b.c.js"] = entry{mode: 0o644}
	if _, err := read(t, linux, e); err != nil {
		t.Fatal(err)
	}
}

// The top folder is the first entry, a folder of mode 0755.
func TestTheTopFolderComesFirstWithItsMode(t *testing.T) {
	root := Root(version, "linux", "amd64")
	pack := func(entries ...*tar.Header) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, h := range entries {
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
		}
		_ = tw.Close()
		_ = gz.Close()
		return buf.Bytes()
	}
	program := &tar.Header{Name: root + "/celikdbmanager", Typeflag: tar.TypeReg, Mode: 0o755}
	for _, c := range []struct {
		name    string
		entries []*tar.Header
		want    string
	}{
		{"of mode 777", []*tar.Header{{Name: root + "/", Typeflag: tar.TypeDir, Mode: 0o777}}, root + " has mode 777, not 755"},
		{"after what it holds", []*tar.Header{program}, "before (or without) the folder"},
		{"as a file", []*tar.Header{{Name: root, Typeflag: tar.TypeReg, Mode: 0o644}}, `the file "` + root + `", which the release does not name`},
	} {
		if _, err := Read(bytes.NewReader(pack(c.entries...)), linux); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("the top folder %s: %v (want %q)", c.name, err, c.want)
		}
	}
}

// A folder, like a file, comes after the folder it is in: one under screens/
// whose folder the archive names after it, or not at all, is refused.
func TestAFolderComesAfterTheFolderItIsIn(t *testing.T) {
	without := whole("linux")
	without["screens/other/deep/"] = entry{mode: 0o755}
	if _, err := read(t, linux, without); err == nil || !strings.Contains(err.Error(), `screens/other/deep" before (or without) the folder it is in`) {
		t.Fatalf("a folder without its folder: %v", err)
	}

	// The same folders, the inner one first.
	root := Root(version, "linux", "amd64")
	e := whole("linux")
	e["screens/other/"] = entry{mode: 0o755}
	e["screens/other/deep/"] = entry{mode: 0o755}
	names := make([]string, 0, len(e))
	for name := range e {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		if name == "screens/other/" {
			names[i], names[i+1] = names[i+1], names[i]
			break
		}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: root + "/", Typeflag: tar.TypeDir, Mode: 0o755})
	for _, name := range names {
		v := e[name]
		hdr := &tar.Header{Name: root + "/" + name, Mode: v.mode, Typeflag: tar.TypeReg, Size: int64(len(v.text))}
		if strings.HasSuffix(name, "/") {
			hdr.Typeflag, hdr.Size = tar.TypeDir, 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(v.text))
	}
	_ = tw.Close()
	_ = gz.Close()
	if _, err := Read(bytes.NewReader(buf.Bytes()), linux); err == nil || !strings.Contains(err.Error(), `screens/other/deep" before (or without) the folder it is in`) {
		t.Fatalf("a folder before its folder: %v", err)
	}
	// In their order, they are taken.
	if _, err := read(t, linux, e); err != nil {
		t.Fatal(err)
	}
}
