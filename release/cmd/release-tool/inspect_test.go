package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/release/manifest"
)

// What the program's build information says is shown quoted in a refusal:
// a control character in the module path or in a setting's name does not
// reach the terminal. (The program is the real one, built for the tests,
// with its build information changed in place, each value to another of
// the same length.)
func TestTheProgramsRefusalsQuoteWhatItsBuildInformationSays(t *testing.T) {
	program, err := os.ReadFile(buildProgram(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{OS: "linux", Arch: "amd64"}
	for _, c := range []struct{ old, new, want string }{
		// "github.com" and "CGO_ENABLED" each by a value of their length.
		{"path\t" + mainPackage + "\n", "path\t\x1b[2J\x07owned" + strings.TrimPrefix(mainPackage, "github.com") + "\n", "the program is \"\\x1b[2J\\aowned/"},
		{"build\tCGO_ENABLED=", "build\tvcs\x1b[2Jxxxx=", "version-control stamp (\"vcs\\x1b[2Jxxxx\")"},
	} {
		// The build information is held twice: where the reader looks for it,
		// and in the variable the runtime reports it from.
		if bytes.Count(program, []byte(c.old)) == 0 {
			t.Fatalf("the program does not hold %q", c.old)
		}
		changed := bytes.ReplaceAll(program, []byte(c.old), []byte(c.new))
		_, err := inspectProgram(changed, m)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.ContainsAny(err.Error(), "\x1b\x07") {
			t.Errorf("%q: %v", c.new, err)
		}
	}
}
