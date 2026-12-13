//go:build !linux

package transfer

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// lookFurther and parentCopies have nothing more to say on a system without
// files in memory.
func lookFurther(io.Writer, string) {}
func parentCopies(io.Writer)        {}

// descriptorsLookedAt: on a system other than Linux the stand-in program does
// not look at the descriptors it inherited. The runner hands none here: its
// handFiles writes a command's files in its directory, which the stand-in
// looks at. On Windows a program cannot be handed one through os/exec at all
// (syscall.StartProcess refuses more than the three standard files), so the
// stand-in does not look for inherited handles there. The test that asks
// says so in its log.
const descriptorsLookedAt = false

// handedDescriptors finds nothing on a system where descriptors are not
// looked at (descriptorsLookedAt).
func handedDescriptors() []string { return nil }

// On a system without files in memory the files are private files of the
// runner's own in the data directory, which the program reads by their paths
// there while it runs.
func checkHanded(t *testing.T, r LocalRunner, s seen) {
	t.Helper()
	var names []string
	for _, p := range s.paths {
		if filepath.Dir(p) != r.Dir || !OwnFile(filepath.Base(p)) || !strings.HasSuffix(p, EndingPrivate) {
			t.Fatalf("the file %q is not a private file of the runner's own in %s", p, r.Dir)
		}
		names = append(names, filepath.Base(p))
	}
	slices.Sort(names)
	dir := slices.Sorted(slices.Values(s.dir))
	if !slices.Equal(dir, names) {
		t.Fatalf("the data directory held %q while the program ran, want %q", dir, names)
	}
}

// noneLeft checks that a run left no file in the data directory.
func noneLeft(t *testing.T, r LocalRunner) {
	t.Helper()
	if entries, err := os.ReadDir(r.Dir); err != nil || len(entries) != 0 {
		t.Fatalf("the data directory holds %v (%v)", entries, err)
	}
}
