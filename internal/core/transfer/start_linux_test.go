//go:build linux

package transfer

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// refusedProgram makes, in a directory of its own, a program that the runner
// finds (a plain file of mode 0755, which lookIn takes) but whose start the
// kernel refuses: a script whose interpreter is a file without any execute
// bit. execve(2) then answers EACCES ("execute permission is denied for the
// file or a script or ELF interpreter"), as it answers for a program on a
// mount without the right to execute, which is what a service's NoExecPaths=
// makes of every path (systemd.exec(5)); this holds for root as well, which
// may run only a file with some execute bit. The start goes through the real
// kernel and Go's real start: only the cause of the EACCES differs from the
// service's. It returns the runner, which looks the program up in that
// directory alone with lookIn, as LocalRunner looks it up in the system's.
func refusedProgram(t *testing.T) LocalRunner {
	t.Helper()
	bin := t.TempDir()
	interpreter := filepath.Join(bin, "interpreter")
	if err := os.WriteFile(interpreter, []byte("not a program\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "standin"), []byte("#!"+interpreter+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return LocalRunner{Dir: t.TempDir(), WaitDelay: time.Second,
		Look: func(p string) (string, error) { return lookIn([]string{bin}, p) }}
}

// A program that is there but that the system does not let the tool start is
// blocked, not missing, for the version question and for a run (with files to
// hand and an input to feed); nothing of the refused start is left: no file in
// the data directory, no file in memory in the tool.
func TestAProgramTheSystemDoesNotLetStartIsBlocked(t *testing.T) {
	r := refusedProgram(t)
	path, err := r.find("standin")
	if err != nil || !strings.HasSuffix(path, "/standin") {
		t.Fatalf("the program is not found: %q %v", path, err)
	}
	// The kernel's own answer, without the runner.
	if err := exec.Command(path).Run(); !errors.Is(err, syscall.EACCES) {
		t.Fatalf("the kernel's answer to the start: %v, want EACCES", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := programCommand("look")
	c.Version = engine.VersionCheck{Args: []string{"--version"}, Pattern: `x`, Least: []int{1}}
	_, err = r.Probe(ctx, c)
	var blocked *BlockedError
	if !errors.As(err, &blocked) || blocked.Program != "standin" {
		t.Fatalf("the version question: %v", err)
	}
	if err := CheckClient(ctx, r, c); !errors.As(err, &blocked) {
		t.Fatalf("the client check: %v", err)
	}
	noneLeft(t, r)

	// A run with an input to feed (the feed is abandoned) and files to hand.
	c.Input, c.Output = engine.StreamFile, engine.StreamLog
	var log []string
	err = r.Run(ctx, c, strings.NewReader("CREATE TABLE a (b int);\n"), nil, func(l string) { log = append(log, l) })
	if !errors.As(err, &blocked) || blocked.Program != "standin" {
		t.Fatalf("the run: %v", err)
	}
	if len(log) != 0 {
		t.Fatalf("a refused program wrote %q", log)
	}
	noneLeft(t, r)
	if f := FailureOf(err, "x.fix"); f.Code != CodeClientBlocked || f.Fix != "" {
		t.Fatalf("failure %+v", f)
	}
}

// A program that is not there stays missing, and one that starts and fails
// stays failed: only a refused start is blocked.
func TestMissingAndFailedProgramsAreNotBlocked(t *testing.T) {
	r := standInRunner(t)
	r.Look = func(string) (string, error) { return filepath.Join(t.TempDir(), "not-there"), nil }
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := programCommand("look")
	c.Version = engine.VersionCheck{Args: []string{"--version"}, Pattern: `x`, Least: []int{1}}
	var missing *MissingError
	if _, err := r.Probe(ctx, c); !errors.As(err, &missing) {
		t.Fatalf("a program not there: %v", err)
	}
	var blocked *BlockedError
	if _, _, err := runTimed(t, r, c); err == nil || errors.As(err, &blocked) {
		t.Fatalf("a run of a program not there: %v", err)
	}
	r = standInRunner(t)
	var exit *ExitError
	if _, _, err := runTimed(t, r, programCommand("fail")); !errors.As(err, &exit) {
		t.Fatalf("a program that fails: %v", err)
	}
}

// refusingWriter refuses every write with an error that, from a start, would
// be a refusal.
type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: "out", Err: syscall.EPERM}
}

// A program that started and ended with the error of the writer its output
// goes to (EPERM here) was not refused its start: the run answers that
// error, not a blocked program.
func TestAStartedProgramIsNeverBlocked(t *testing.T) {
	r := standInRunner(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// "version" writes one short line, so that the program ends well before
	// it notices that nobody reads it.
	err := r.Run(ctx, programCommand("version"), nil, refusingWriter{}, func(string) {})
	var blocked *BlockedError
	if errors.As(err, &blocked) || !errors.Is(err, syscall.EPERM) {
		t.Fatalf("the run: %v, want the writer's error", err)
	}
	noneLeft(t, r)
}

// The errors a start can give: only EACCES and EPERM, in a working directory
// the tool may enter, are a refusal of the program.
func TestTheStartsErrorsThatAreARefusal(t *testing.T) {
	dir := t.TempDir()
	start := func(errno syscall.Errno) error {
		return &fs.PathError{Op: "fork/exec", Path: "/usr/bin/standin", Err: errno}
	}
	for _, c := range []struct {
		err     error
		dir     string
		refused bool
	}{
		{start(syscall.EACCES), dir, true},
		{start(syscall.EPERM), dir, true},
		{start(syscall.EACCES), "", true},
		// The working directory cannot be entered: the refusal may be its.
		{start(syscall.EACCES), filepath.Join(dir, "not-there"), false},
		{start(syscall.ENOENT), dir, false},
		{start(syscall.ENOEXEC), dir, false},
		{start(syscall.ETXTBSY), dir, false},
		{exec.ErrNotFound, dir, false},
		{context.Canceled, dir, false},
	} {
		if got := startRefused(c.err, c.dir); got != c.refused {
			t.Errorf("%v in %q: refused %v, want %v", c.err, c.dir, got, c.refused)
		}
	}
}
