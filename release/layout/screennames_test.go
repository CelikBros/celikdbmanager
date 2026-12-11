package layout

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strconv"
	"strings"
	"testing"
)

// refusedScreenNames are names under screens/ that a file system reads as
// another name, or does not take, each with what the refusal says. (The
// carrier's check is tested with the reviewer's names in release-verify.)
var refusedScreenNames = []struct{ Name, Want string }{
	// A short name in the 8.3 form: on a volume with short names, another
	// spelling of a longer name.
	{"screens/INDEX~1.HTM", `'~'`},
	{"screens/assets/APP~1.JS", `'~'`},
	// Device names, alone or with an extension, in any case.
	{"screens/NUL", `"NUL", that Windows keeps for a device`},
	{"screens/CON", `"CON", that Windows keeps for a device`},
	{"screens/nul.js", "keeps for a device"},
	{"screens/Con.tar.gz", "keeps for a device"},
	{"screens/prn.html", "keeps for a device"},
	{"screens/assets/aux.css", "keeps for a device"},
	{"screens/COM0", "keeps for a device"},
	{"screens/com9.js", "keeps for a device"},
	{"screens/LPT1.txt", "keeps for a device"},
	{"screens/lpt0", "keeps for a device"},
	// The characters Windows does not take in a name.
	{"screens/a*b.js", `'*'`},
	{"screens/a?b.js", `'?'`},
	{"screens/a<b.js", `'<'`},
	{"screens/a>b.js", `'>'`},
	{"screens/a|b.js", `'|'`},
	{`screens/a"b.js`, `'"'`},
	// Control characters and line ends.
	{"screens/a\x01b.js", `'\x01'`},
	{"screens/a\nb.js", `'\n'`},
	{"screens/a\rb.js", `'\r'`},
	{"screens/a\tb.js", `'\t'`},
	{"screens/a\x7fb.js", `'\x7f'`},
	// One name composed and decomposed (U+00E9; "e" and U+0301): one on
	// some file systems, two on others. Neither is taken.
	{"screens/caf\u00e9.js", "U+00E9"},
	{"screens/cafe\u0301.js", "U+0301"},
	// Letters outside ASCII whose last byte is an ASCII letter or digit
	// (U+0130, U+FF41).
	{"screens/\u0130ndex.js", "U+0130"},
	{"screens/\uff41pp.js", "U+FF41"},
	// Others outside the list.
	{"screens/a b.js", `' '`},
	{"screens/a+b.js", `'+'`},
	{"screens/a$b.js", `'$'`},
	{"screens/-a.js", "begins with neither a letter nor a digit"},
	{"screens/_a.js", "begins with neither a letter nor a digit"},
	{"screens/" + strings.Repeat("a", maxScreenPart+1), "a part longer than 64 characters"},
}

// Each name of refusedScreenNames is refused, as a file and as a folder, and
// the refusal shows it quoted (no control character reaches the message).
func TestTheScreensNamesAreFromAList(t *testing.T) {
	for _, c := range refusedScreenNames {
		for _, folder := range []bool{false, true} {
			e := whole("linux")
			if folder {
				e[c.Name+"/"] = entry{mode: 0o755}
			} else {
				e[c.Name] = entry{mode: 0o644, text: "x"}
			}
			_, err := read(t, linux, e)
			if err == nil || !strings.Contains(err.Error(), c.Want) {
				t.Errorf("%q (folder %v): %v (want %s)", c.Name, folder, err, c.Want)
				continue
			}
			if strings.ContainsAny(err.Error(), "\x01\n\r\t\x7f") {
				t.Errorf("%q: the message holds a control character: %q", c.Name, err)
			}
		}
	}
}

// What the screens' build writes is taken, and so is each bound itself;
// names that only look like a device's are not one.
func TestTheScreensBuildsNamesAreTaken(t *testing.T) {
	e := whole("linux")
	for _, name := range []string{
		// The build's names (the bundler's hashes use '-' and '_').
		"screens/favicon.svg", "screens/look.js", "screens/assets/index-B9TfwtoZ.css", "screens/assets/index-tG9_Jp5F.js",
		"screens/assets/a-_.b", "screens/0.js", "screens/Z_z-9.x.y",
		// Not devices.
		"screens/CONSOLE.js", "screens/com10.js", "screens/LPTX", "screens/nul2", "screens/auxiliary.css", "screens/COM", "screens/con-1.js",
		// The bounds.
		"screens/" + strings.Repeat("p", maxScreenPart),
	} {
		e[name] = entry{mode: 0o644, text: "x"}
	}
	if _, err := read(t, linux, e); err != nil {
		t.Fatal(err)
	}
	// A name of exactly maxScreenName characters under screens/ is taken;
	// one more is refused.
	long := func(n int) map[string]entry {
		e := whole("linux")
		dir := "screens"
		rest := n
		for rest > maxScreenPart {
			dir += "/" + strings.Repeat("d", maxScreenPart)
			e[dir+"/"] = entry{mode: 0o755}
			rest -= maxScreenPart + 1
		}
		e[dir+"/"+strings.Repeat("f", rest)] = entry{mode: 0o644, text: "x"}
		return e
	}
	if _, err := read(t, linux, long(maxScreenName)); err != nil {
		t.Fatalf("a name of %d characters: %v", maxScreenName, err)
	}
	if _, err := read(t, linux, long(maxScreenName+1)); err == nil || !strings.Contains(err.Error(), "a name longer than 128 characters") {
		t.Fatalf("a name of %d characters: %v", maxScreenName+1, err)
	}
}

// screenName refuses an empty part (Read never gives it one: a name that is
// not plain is refused before).
func TestAnEmptyPartIsNotAScreensName(t *testing.T) {
	for _, sub := range []string{"a//b", "a/", "/a"} {
		if err := screenName(sub); err == nil || !strings.Contains(err.Error(), "empty part") {
			t.Errorf("%q: %v", sub, err)
		}
	}
	if err := screenName("a/b"); err != nil {
		t.Fatal(err)
	}
}

// No refusal of Read holds a control character of a name it read: names
// with escape sequences, line ends and other control characters, in every
// place an entry can be refused (outside the top folder, not plain, twice,
// in other case, of another kind, before its folder, not named, under
// screens/), are shown quoted.
func TestNoRefusalHoldsAControlCharacter(t *testing.T) {
	for _, bad := range []string{"\x1b]0;owned\x07", "\x1b[2J", "a\nb", "a\rb", "\x7f", "\x9b31m"} {
		root := Root(version, "linux", "amd64")
		cases := map[string]map[string]entry{
			"a file not named":       {"junk" + bad: {mode: 0o644, text: "x"}},
			"a folder not named":     {"junk" + bad + "/": {mode: 0o755}},
			"before its folder":      {"screens/x" + bad + "/a.js": {mode: 0o644, text: "x"}},
			"under screens/":         {"screens/x" + bad: {mode: 0o644, text: "x"}},
			"a folder of screens/":   {"screens/x" + bad + "/": {mode: 0o755}},
			"of another kind":        {"screens/x" + bad + "l": {mode: 0o777, typ: tar.TypeSymlink}},
			"in other case":          {"JUNK" + bad: {mode: 0o644}, "junk" + bad: {mode: 0o644}},
			"not plain":              {"a/../junk" + bad: {mode: 0o644}},
			"a part ending in a dot": {"junk" + bad + ".": {mode: 0o644}},
		}
		for name, add := range cases {
			e := whole("linux")
			for k, v := range add {
				e[k] = v
			}
			_, err := read(t, linux, e)
			if err == nil {
				t.Errorf("%q %s: taken", bad, name)
				continue
			}
			if !printable(err.Error()) {
				t.Errorf("%q %s: a control character in %q", bad, name, err.Error())
			}
		}
		// Outside the top folder.
		if _, err := Read(bytes.NewReader(packNames(t, root+"/", "other"+bad)), linux); err == nil ||
			!printable(err.Error()) {
			t.Errorf("%q outside the top folder: %v", bad, err)
		}
	}
}

// printable says whether s is of printable ASCII only (a refusal shows a
// name read from the archive quoted, so a byte outside it never reaches the
// message).
func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// packNames packs empty regular files (a name ending in "/" is a folder) in
// the order given.
func packNames(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, n := range names {
		h := &tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o644}
		if strings.HasSuffix(n, "/") {
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

// plainParts holds its rule for every part of a name, the first, a middle
// one and the last, on its own (Read also refuses an entry before the folder
// it is in, which would otherwise show a folder's name first as the last
// part of its own entry).
func TestPlainPartsLooksAtEveryPart(t *testing.T) {
	for _, bad := range []string{"x.", "x ", "x:y", `x\y`} {
		for _, name := range []string{bad + "/b/c", "a/" + bad + "/c", "a/b/" + bad, bad} {
			err := plainParts(name)
			if err == nil || !strings.Contains(err.Error(), strconv.Quote(bad)) {
				t.Errorf("%q: %v", name, err)
			}
		}
	}
	for _, name := range []string{"a", "a/b.c/d", "a.b/c d/e", "celikdbmanager-v0.1.0-linux-amd64/RELEASE", ".a/b"} {
		if err := plainParts(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
}
