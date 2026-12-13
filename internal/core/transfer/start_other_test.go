//go:build !linux

package transfer

import (
	"context"
	"errors"
	"io/fs"
	"syscall"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// On a system other than Linux no start is told a refusal (start_other.go):
// a program that could not be started is answered as before, missing for the
// version question.
func TestNoStartIsBlockedOnThisSystem(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EACCES, syscall.EPERM} {
		if startRefused(&fs.PathError{Op: "fork/exec", Path: "standin", Err: errno}, "") {
			t.Fatalf("%v was taken for a refused start", errno)
		}
	}
	r := standInRunner(t)
	// A folder in the place of the program: found by the stand-in look, and
	// not a program the system can start.
	folder := t.TempDir()
	r.Look = func(string) (string, error) { return folder, nil }
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := programCommand("look")
	c.Version = engine.VersionCheck{Args: []string{"--version"}, Pattern: `x`, Least: []int{1}}
	var missing *MissingError
	if _, err := r.Probe(ctx, c); !errors.As(err, &missing) {
		t.Fatalf("the version question: %v", err)
	}
	noneLeft(t, r)
}
