package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The short licences' texts as projects ship them, with a holder of our
// own making.
const (
	mitText = `MIT License

Copyright (c) 2026 The authors of a test package

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
`
	bsdHead = `Copyright (c) 2026, The authors of a test package
All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.

2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.
`
	bsdThird = `
3. Neither the name of the copyright holder nor the names of its
   contributors may be used to endorse or promote products derived from
   this software without specific prior written permission.
`
	bsdTail = `
THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
`
	iscText = `ISC License

Copyright (c) 2026 The authors of a test package

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.
`
	unknownText = `Copyright (c) 2026 The authors of a test package

You may use this software only on Tuesdays, and you may not pass it on.
`
)

func TestShortLicencesAreRecognisedByTheirText(t *testing.T) {
	reflowed := strings.Join(strings.Fields(mitText), " ")
	for _, c := range []struct{ name, text, want string }{
		{"MIT", mitText, idMIT},
		{"MIT with CRLF line ends", strings.ReplaceAll(mitText, "\n", "\r\n"), idMIT},
		{"MIT on one line", reflowed, idMIT},
		{"MIT with the holder after the terms", strings.Replace(mitText, "Copyright (c) 2026 The authors of a test package", "", 1) + "\nCopyright 2026 The authors\n", idMIT},
		{"BSD 2-clause", bsdHead + bsdTail, idBSD2},
		{"BSD 3-clause", bsdHead + bsdThird + bsdTail, idBSD3},
		{"BSD 3-clause with the holder's name", bsdHead + strings.Replace(bsdThird, "the copyright holder", "the Holders of a Test Package", 1) + bsdTail, idBSD3},
		{"ISC", iscText, idISC},
		{"ISC with and instead of and/or", strings.Replace(iscText, "and/or", "and", 1), idISC},
	} {
		got, err := recognise([]byte(c.text))
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v (want %s)", c.name, got, err, c.want)
		}
	}
}

// What is not exactly one known licence fails, with a reason: the notices
// never guess.
func TestALicenceThatIsNotRecognisedFails(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"an unknown licence", unknownText, "none of the licences"},
		{"an empty file", "", "none of the licences"},
		{"MIT with a word changed", strings.Replace(mitText, "free of charge", "for a fee", 1), "none of the licences"},
		{"MIT without its disclaimer", mitText[:strings.Index(mitText, "THE SOFTWARE IS")], "none of the licences"},
		{"MIT twice", mitText + mitText, "more than once"},
		{"MIT and BSD in one file", mitText + bsdHead + bsdTail, "it holds the MIT terms and"},
		{"MIT and a short grant", mitText + "\nRedistribution is allowed.\n", "words of another grant"},
		{"MIT and another grant", mitText + "\nPermission is also given to sell it on Tuesdays.\n", "words of another grant"},
		{"MIT after a long preamble", strings.Repeat("Some words of a preamble here. ", 15) + mitText, "more than a title"},
		{"BSD with a clause of its own", bsdHead + "\n4. Every copy must be printed in red.\n" + bsdTail, "none of the licences"},
		{"a BSD name longer than a name", bsdHead + strings.Replace(bsdThird, "the copyright holder", strings.Repeat("very ", 13)+"long", 1) + bsdTail, "none of the licences"},
	} {
		got, err := recognise([]byte(c.text))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %q, %v (want an error with %q)", c.name, got, err, c.want)
		}
	}
}

func TestWordsLeaveOutWhatCopiesDifferIn(t *testing.T) {
	got := strings.Join(words([]byte("(a) Version 2.0, see <https://x.example/LICENSE-2.0> and http://y\r\n© 2026")), " ")
	if got != "version see example license and" {
		t.Fatalf("words: %q", got)
	}
}

// The long licences are recognised by the sums of their texts. The texts
// are not in the repository: they are read where this computer has them,
// in the installed screen packages that declare one of them (when the
// packages are installed) and in the module cache folders of the modules
// the program links. Each copy is recognised as what it declares, or fails;
// never as another licence; and one word more makes it fail.
func TestLongLicencesAreRecognisedByTheirSums(t *testing.T) {
	type copy struct {
		where, declared string
		text            []byte
	}
	var copies []copy
	pkgs, _ := filepath.Glob(filepath.Join("..", "..", "..", "web", "node_modules", "*", "package.json"))
	for _, pj := range pkgs {
		var p struct {
			License string `json:"license"`
		}
		data, err := os.ReadFile(pj)
		if err != nil || json.Unmarshal(data, &p) != nil || (p.License != idMPL2 && p.License != idApache2) {
			continue
		}
		dir := filepath.Dir(pj)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if licenceFile.MatchString(e.Name()) {
				text, _ := os.ReadFile(filepath.Join(dir, e.Name()))
				copies = append(copies, copy{dir, p.License, text})
			}
		}
	}
	if testing.Short() {
		t.Log("the module cache's copies need the program built; skipped with -short")
	} else {
		goroot, modcache := goEnv(t)
		mods, err := goModules(buildProgram(t, "0.1.0"), goroot, modcache)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range mods {
			if m.licence == idMPL2 || m.licence == idApache2 {
				copies = append(copies, copy{m.name, m.licence, m.text})
			}
		}
	}
	recognised := map[string]int{}
	for _, c := range copies {
		got, err := recognise(c.text)
		if err != nil {
			t.Logf("%s declares %s and is not recognised (it is changed from the licence as it ships): %v", c.where, c.declared, err)
			continue
		}
		if got != c.declared {
			t.Errorf("%s declares %s and is recognised as %s", c.where, c.declared, got)
		}
		recognised[got]++
		if more, err := recognise(append(append([]byte{}, c.text...), " and one word more"...)); err == nil {
			t.Errorf("%s with a word more is recognised as %s", c.where, more)
		}
		// A word changed in the terms (a third into the text, where every
		// long licence has its terms).
		third := len(c.text) / 3
		if i := strings.Index(string(c.text[third:]), " the "); i >= 0 {
			changed := string(c.text[:third+i]) + " a " + string(c.text[third+i+len(" the "):])
			if got, err := recognise([]byte(changed)); err == nil {
				t.Errorf("%s with a word changed in its terms is recognised as %s", c.where, got)
			}
		}
		if strings.Contains(string(c.text), "END OF TERMS AND CONDITIONS") {
			cut := c.text[:strings.Index(string(c.text), "END OF TERMS AND CONDITIONS")+len("END OF TERMS AND CONDITIONS")]
			if got, err := recognise(cut); err != nil || got != idApache2 {
				t.Errorf("%s, its terms without the appendix: %q %v", c.where, got, err)
			}
		}
	}
	t.Logf("copies recognised by their sums: %v of %d found", recognised, len(copies))
	if len(copies) > 0 && len(recognised) == 0 {
		t.Fatal("no copy of a long licence on this computer is recognised")
	}
}
