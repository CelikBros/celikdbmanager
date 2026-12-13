package transfer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The runner's tests start a real program: the test program itself, which
// acts as a client program when it is given programMarker after the test
// flags (TestStandInProcess). The runner gives it no environment of the
// tool's, so the marker travels as an argument.
const programMarker = "cdm-stand-in-program"

// TestStandInProcess is the client program of the runner's tests. Run as a
// test, it does nothing.
func TestStandInProcess(t *testing.T) {
	for i, a := range os.Args {
		if a == programMarker {
			os.Exit(actAsProgram(os.Args[i+1:]))
		}
	}
}

// actAsProgram does what the first argument says and returns the exit status:
//
//   - look: writes on its standard output, one per line, its environment
//     ("env NAME=VALUE"), each file an argument "--file=PATH" names (its path,
//     its content, and on Linux its mode, kind and whether it can be written),
//     and the names in its working directory ("dir NAME"); on Linux also
//     whether its parent still holds a file in memory of the runner's.
//   - fail: ends with status 3.
//   - wait: waits until it is stopped (at most a minute).
//   - version: writes "standin VERSION file=WHAT", VERSION from its variable
//     STAND_IN_VERSION ("1.0" when it has none), WHAT "ok" when the file its
//     variable STAND_IN_FILE names holds the first file's content.
//   - probe: writes "standin VERSION handed=WHAT", VERSION as for version,
//     WHAT what it finds of a command's files (handedToProbe); the arguments
//     after it that do not start with "--file=" name the variables to look
//     for.
func actAsProgram(args []string) int {
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "fail":
		return 3
	case "probe":
		v := os.Getenv("STAND_IN_VERSION")
		if v == "" {
			v = "1.0"
		}
		var names []string
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "--file=") {
				names = append(names, a)
			}
		}
		fmt.Printf("standin %s handed=%s\n", v, strings.Join(handedToProbe(names), ","))
		return 0
	case "version":
		v := os.Getenv("STAND_IN_VERSION")
		if v == "" {
			v = "1.0"
		}
		what := "none"
		if name := os.Getenv("STAND_IN_FILE"); name != "" {
			what = "named"
			if b, err := os.ReadFile(name); err == nil && string(b) == firstSecret {
				what = "ok"
			}
		}
		if bytes.Contains([]byte(strings.Join(os.Args, "\x00")), []byte("--file=")) {
			what += "+args"
		}
		if w := os.Getenv("STAND_IN_WARN"); w != "" {
			fmt.Fprintln(os.Stderr, w)
		}
		fmt.Printf("standin %s file=%s\n", v, what)
		return 0
	case "wait":
		fmt.Println("waiting")
		time.Sleep(time.Minute)
		return 4
	case "look":
	default:
		return 2
	}
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	for _, e := range os.Environ() {
		fmt.Fprintln(w, "env", e)
	}
	for _, a := range args[1:] {
		path, ok := strings.CutPrefix(a, "--file=")
		if !ok {
			continue
		}
		fmt.Fprintln(w, "file-path", path)
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(w, "file-error", err)
			continue
		}
		fmt.Fprintln(w, "file-content", strconv.Quote(string(data)))
		lookFurther(w, path)
	}
	entries, _ := os.ReadDir(".")
	for _, e := range entries {
		fmt.Fprintln(w, "dir", e.Name())
	}
	parentCopies(w)
	return 0
}

// handedToProbe is what the stand-in program finds of a command's files by
// every means a run hands them (Runner.Run), each as one word:
//
//   - "env:NAME" for each variable of names that it has at all, even empty:
//     a variable that names a file of the command is not given to a probe;
//   - "env-path:NAME" and "arg:I" for each variable and each argument whose
//     value names a file the way the runner names one (a descriptor's path,
//     /dev/fd/N on Linux; a private file's ending, EndingPrivate, elsewhere)
//     or a file that holds a command file's content;
//   - "dir:secret" for each entry of its working directory, the runner's
//     directory, where a run's files are written on a system without files in
//     memory, that holds a command file's content, "dir:other" for any other
//     entry, "dir:unreadable" when the directory cannot be read;
//   - "fd:N" for each descriptor it inherited that is a command file
//     (handedDescriptors; on a system where the runner cannot hand one,
//     nothing, as descriptorsLookedAt says).
//
// It answers ["none"] when it finds nothing.
func handedToProbe(names []string) []string {
	var found []string
	for _, n := range names {
		if _, ok := os.LookupEnv(n); ok {
			found = append(found, "env:"+n)
		}
	}
	for _, e := range os.Environ() {
		if name, value, _ := strings.Cut(e, "="); namesAFile(value) {
			found = append(found, "env-path:"+name)
		}
	}
	for i, a := range os.Args[1:] {
		if namesAFile(a) {
			found = append(found, "arg:"+strconv.Itoa(i+1))
		}
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		found = append(found, "dir:unreadable")
	}
	for _, e := range entries {
		if holdsSecret(e.Name()) {
			found = append(found, "dir:secret")
		} else {
			found = append(found, "dir:other")
		}
	}
	found = append(found, handedDescriptors()...)
	if len(found) == 0 {
		return []string{"none"}
	}
	return found
}

// namesAFile reports whether a value names a file the way the runner names a
// command's file, or names a file that holds one's content: the whole value,
// or what follows its first "=" (an argument such as --file=PATH, a variable
// such as service=PATH).
func namesAFile(v string) bool {
	if strings.Contains(v, "/dev/fd/") || strings.Contains(v, EndingPrivate) {
		return true
	}
	if holdsSecret(v) {
		return true
	}
	_, after, ok := strings.Cut(v, "=")
	return ok && holdsSecret(after)
}

// holdsSecret reports whether path is a plain file that holds the content of
// one of the stand-in command's files.
func holdsSecret(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && (string(data) == firstSecret || string(data) == secondSecret)
}

// seen is what the stand-in program wrote of what it was handed.
type seen struct {
	env      []string
	paths    []string
	contents []string
	lines    []string // every line, for what a system's own test reads
	dir      []string
}

func (s seen) has(line string) bool { return slices.Contains(s.lines, line) }

func readSeen(t *testing.T, out []byte) seen {
	t.Helper()
	var s seen
	for _, line := range strings.Split(strings.TrimRight(string(out), "\r\n"), "\n") {
		line = strings.TrimRight(line, "\r")
		s.lines = append(s.lines, line)
		word, rest, _ := strings.Cut(line, " ")
		switch word {
		case "env":
			s.env = append(s.env, rest)
		case "file-path":
			s.paths = append(s.paths, rest)
		case "file-content":
			c, err := strconv.Unquote(rest)
			if err != nil {
				t.Fatalf("line %q: %v", line, err)
			}
			s.contents = append(s.contents, c)
		case "file-error":
			t.Fatalf("the program could not read its file: %s", rest)
		case "dir":
			s.dir = append(s.dir, rest)
		}
	}
	return s
}

// standInRunner is a LocalRunner whose every program is the test program.
func standInRunner(t *testing.T) LocalRunner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := LocalRunner{Dir: t.TempDir(), Look: func(string) (string, error) { return exe, nil }, WaitDelay: time.Second}
	if runtime.GOOS == "windows" {
		r.Home = filepath.Join(t.TempDir(), "no-home")
	}
	return r
}

// The secrets of the stand-in's files: no password of anything.
const (
	firstSecret  = "stand-in secret, first file"
	secondSecret = "[client]\nstand-in secret, second file\n"
)

// programCommand is a command of the stand-in program: the action, then the
// arguments, with two files, the first named by an argument and a variable,
// the second by an argument.
func programCommand(action string) engine.Command {
	return engine.Command{
		Program: "standin",
		Args: []engine.Arg{{Text: "-test.run=^TestStandInProcess$"}, {Text: programMarker}, {Text: action},
			{Text: "--file=", File: "first"}, {Text: "--file=", File: "second"}},
		Env: []engine.EnvVar{{Name: "STAND_IN_LANG", Value: "C"}, {Name: "STAND_IN_FILE", File: "first"}},
		Files: []engine.CommandFile{{Name: "first", Content: engine.NewSecret(firstSecret)},
			{Name: "second", Content: engine.NewSecret(secondSecret)}},
		Output:  engine.StreamFile,
		Version: engine.VersionCheck{Pattern: `x`, Least: []int{1}},
	}
}

// runTimed runs a command with a deadline that fails the test clearly.
func runTimed(t *testing.T, r LocalRunner, c engine.Command) ([]byte, []string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var out bytes.Buffer
	var log []string
	err := r.Run(ctx, c, nil, &out, func(l string) { log = append(log, l) })
	if ctx.Err() != nil {
		t.Fatalf("the stand-in program did not end within its deadline; log %q", log)
	}
	return out.Bytes(), log, err
}

// The program gets exactly the runner's own variables and the command's, none
// of the tool's process; it reads each file it is handed by the path it is
// told, with the content the command gave; nothing of the files is left once
// Run returns. How the files are handed is each system's own (checkHanded).
func TestTheProgramIsHandedItsFilesAndNoEnvironmentOfTheTools(t *testing.T) {
	t.Setenv("CDM_TOOL_ONLY_MARKER", "set in the tool's own process")
	r := standInRunner(t)
	exe, _ := r.Look("standin")
	base, err := r.baseEnv(exe)
	if err != nil {
		t.Fatal(err)
	}
	out, log, err := runTimed(t, r, programCommand("look"))
	if err != nil {
		t.Fatalf("run: %v; log %q", err, log)
	}
	s := readSeen(t, out)
	if len(s.paths) != 2 || !slices.Equal(s.contents, []string{firstSecret, secondSecret}) {
		t.Fatalf("the program was handed %q holding %q", s.paths, s.contents)
	}
	want := append(append([]string{}, base...), "STAND_IN_LANG=C", "STAND_IN_FILE="+s.paths[0])
	got := s.env
	if runtime.GOOS == "windows" {
		// Go's os/exec adds the system's root to a program's environment on
		// Windows, which a program there needs to start (see baseEnv).
		got = slices.DeleteFunc(slices.Clone(got), func(e string) bool {
			return strings.HasPrefix(strings.ToUpper(e), "SYSTEMROOT=")
		})
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("the program's environment is %q, want %q", got, want)
	}
	for _, e := range s.env {
		if strings.HasPrefix(e, "CDM_TOOL_ONLY_MARKER=") {
			t.Fatalf("a variable of the tool's own process reached the program: %q", e)
		}
	}
	checkHanded(t, r, s)
	noneLeft(t, r)
}

// Whatever way a run ends (the program fails, it is stopped, it cannot be
// started), the files made for it are gone when Run returns.
func TestTheFilesAreGoneHoweverTheRunEnds(t *testing.T) {
	t.Run("the program fails", func(t *testing.T) {
		r := standInRunner(t)
		_, _, err := runTimed(t, r, programCommand("fail"))
		var exit *ExitError
		if !errors.As(err, &exit) || exit.Status != 3 {
			t.Fatalf("run: %v", err)
		}
		noneLeft(t, r)
	})
	t.Run("the program is stopped", func(t *testing.T) {
		r := standInRunner(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := programCommand("wait")
		c.Output = engine.StreamLog
		started := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		go func() {
			done <- r.Run(ctx, c, nil, nil, func(line string) {
				if line == "waiting" {
					once.Do(func() { close(started) })
				}
			})
		}()
		select {
		case <-started:
		case <-time.After(time.Minute):
			t.Fatal("the stand-in program did not start within a minute")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("a stopped run: %v", err)
			}
		case <-time.After(time.Minute):
			t.Fatal("the stopped run did not end within a minute")
		}
		noneLeft(t, r)
	})
	t.Run("the program cannot start", func(t *testing.T) {
		r := standInRunner(t)
		missing := filepath.Join(t.TempDir(), "not-there")
		r.Look = func(string) (string, error) { return missing, nil }
		if _, _, err := runTimed(t, r, programCommand("look")); err == nil {
			t.Fatal("a program that is not there ran")
		}
		noneLeft(t, r)
	})
}

// The private files of a system without files in memory are the runner's own
// (a name OwnFile takes, with EndingPrivate), hold the content, are closed to
// other accounts, and are removed by release; this runs on every system.
func TestPrivateFilesAreTheRunnersOwnAndRemoved(t *testing.T) {
	dir := t.TempDir()
	h, err := writeFiles(dir, programCommand("look").Files)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.disk) != 2 || len(h.extra) != 0 {
		t.Fatalf("handed %+v", h)
	}
	for i, want := range []string{firstSecret, secondSecret} {
		p := h.paths[[]string{"first", "second"}[i]]
		if filepath.Dir(p) != dir || !OwnFile(filepath.Base(p)) || !strings.HasSuffix(p, EndingPrivate) {
			t.Fatalf("the file %q is not the runner's own in %s", p, dir)
		}
		data, err := os.ReadFile(p)
		if err != nil || string(data) != want {
			t.Fatalf("the file holds %q (%v)", data, err)
		}
		if st, err := os.Stat(p); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
			t.Fatalf("the file %q: %v %v", p, st.Mode(), err)
		}
	}
	h.release()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("release left %v", entries)
	}
	// A directory that cannot take them leaves nothing.
	if _, err := writeFiles(filepath.Join(dir, "missing"), programCommand("look").Files); err == nil {
		t.Fatal("files were written in a directory that does not exist")
	}
}

// The version is asked of exactly what will run: the program under the
// command's own environment. A program that picks the client by a variable
// (as a wrapper picks one by the port) answers for the client the run gets,
// not for the one a bare environment would get. The program, not yet
// accepted, is handed no file of the command and no variable that names one.
func TestTheVersionIsAskedUnderTheCommandsEnvironment(t *testing.T) {
	r := standInRunner(t)
	c := programCommand("look")
	c.Env = append(c.Env, engine.EnvVar{Name: "STAND_IN_VERSION", Value: "17.2"})
	c.Version = engine.VersionCheck{
		Args:    []string{"-test.run=^TestStandInProcess$", programMarker, "version"},
		Pattern: `^standin (\d+)\.(\d+) file=none$`,
		Least:   []int{17},
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := CheckClient(ctx, r, c); err != nil {
		t.Fatalf("the version under the command's environment: %v", err)
	}
	c.Env[len(c.Env)-1].Value = "16.9"
	var old *OldError
	if err := CheckClient(ctx, r, c); !errors.As(err, &old) || old.Found != "16.9" {
		t.Fatalf("an older client under the command's environment: %v", err)
	}
	// A wrapper that picks the client writes its own warning on the
	// standard error before the client's version on the standard output
	// (a system's wrapper that picks one of several installed versions of a
	// client, seen on the second lab machine): the version is read.
	c.Env[len(c.Env)-1].Value = "17.2"
	c.Env = append(c.Env, engine.EnvVar{Name: "STAND_IN_WARN", Value: "Warning: no default target is chosen."})
	if err := CheckClient(ctx, r, c); err != nil {
		t.Fatalf("the version after a wrapper's warning: %v", err)
	}
	noneLeft(t, r)
}

// The question for a client program's version hands the program none of the
// command's files, by any means a run hands them (Runner.Probe): no
// descriptor it inherits, no file in the runner's directory, no path in an
// argument or a variable, and no variable whose entry names a file, not even
// one left empty. The stand-in program looks for each (handedToProbe). The
// same look in a run, which is handed the files, comes first: it shows that
// the look sees every means this system has, so that "none" from the probe
// is a finding, not a blind spot.
func TestTheVersionQuestionIsHandedNoFileOfTheCommand(t *testing.T) {
	r := standInRunner(t)
	names := []string{"STAND_IN_FILE", "STAND_IN_OPTIONS"}
	look := append([]string{"-test.run=^TestStandInProcess$", programMarker, "probe"}, names...)
	c := programCommand("probe")
	c.Args = nil
	for _, a := range look {
		c.Args = append(c.Args, engine.Arg{Text: a})
	}
	c.Args = append(c.Args, engine.Arg{Text: "--file=", File: "first"}, engine.Arg{Text: "--file=", File: "second"})
	// STAND_IN_FILE names the first file by its path alone, STAND_IN_OPTIONS
	// the second after a text of its own.
	c.Env = append(c.Env, engine.EnvVar{Name: "STAND_IN_OPTIONS", Value: "service=", File: "second"},
		engine.EnvVar{Name: "STAND_IN_VERSION", Value: "17.2"})
	c.Version = engine.VersionCheck{Args: look, Pattern: `^standin (\d+)\.(\d+) `, Least: []int{17}}

	// The run: every means of this system is seen.
	out, log, err := runTimed(t, r, c)
	if err != nil {
		t.Fatalf("run: %v; log %q", err, log)
	}
	line, _, _ := strings.Cut(string(out), "\n")
	words := strings.Split(strings.TrimPrefix(strings.TrimSpace(line), "standin 17.2 handed="), ",")
	want := []string{"env:STAND_IN_FILE", "env:STAND_IN_OPTIONS", "env-path:STAND_IN_FILE", "env-path:STAND_IN_OPTIONS",
		"arg:" + strconv.Itoa(len(look)+1), "arg:" + strconv.Itoa(len(look)+2)}
	if descriptorsLookedAt {
		// Linux: the files are inherited as descriptors 3 and 4, and nothing
		// is written in the runner's directory.
		want = append(want, "fd:3", "fd:4")
	} else {
		// Elsewhere the files are written in the runner's directory.
		want = append(want, "dir:secret", "dir:secret")
	}
	slices.Sort(want)
	slices.Sort(words)
	if !slices.Equal(words, want) {
		t.Fatalf("in a run the stand-in found %q, want %q: its look does not see what a run is handed", words, want)
	}
	noneLeft(t, r)
	if !descriptorsLookedAt {
		t.Log("descriptors are not looked for on this system: the runner hands none here (handFiles writes the files " +
			"in its directory), and on Windows a program cannot be handed one through os/exec at all " +
			"(syscall.StartProcess refuses more than the three standard files)")
	}

	// The probe: nothing.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := r.Probe(ctx, c)
	if err != nil || got != "standin 17.2 handed=none" {
		t.Fatalf("the version question was answered %q (%v), want %q: the program was handed a file of the command, "+
			"or a variable that names one", got, err, "standin 17.2 handed=none")
	}
	noneLeft(t, r)
}
