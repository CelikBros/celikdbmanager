package app

import (
	"os"
	"path/filepath"
	"testing"
)

// A file, a pipe and the null device are not terminals. The null device is a
// character device, which the earlier check took for a terminal: the setup code
// was then written to whatever collected it.
func TestOnlyATerminalIsATerminal(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if info, err := null.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		t.Fatalf("%s is not a character device here (%v); the test proves less", os.DevNull, err)
	}
	for name, f := range map[string]*os.File{"a file": file, "a pipe's end": w, "the null device": null} {
		if IsTerminal(f) {
			t.Errorf("%s was taken for a terminal", name)
		}
	}
	if f := openTerminal(t); f != nil && !IsTerminal(f) {
		t.Errorf("a terminal (%s) was not taken for one", f.Name())
	}
}
