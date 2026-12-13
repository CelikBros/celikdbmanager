// Package transfer is the core's side of export and import: the runner that
// starts an engine's client program as a driver describes it (engine.Command),
// and the jobs of one sign-in around it (Manager).
//
// The core never names an engine here: what program runs, with which
// arguments, comes from the driver; the runner only finds the program, hands
// it its files, streams and environment, and says clearly when it is missing
// or older than the work needs.
package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Runner runs the client programs a driver describes. The program on its own
// uses LocalRunner, which starts the programs of its own computer; StandIn
// takes its place in tests. A program given no runner offers neither exports
// nor imports.
type Runner interface {
	// Probe runs c's program with c.Version.Args (each a plain text) in
	// place of c's arguments, under c's own environment, so that the version
	// is asked of exactly the program the run would start (a wrapper that
	// picks the client by a variable, the port for one, picks the same), but
	// without c's files and without the variables that name one of them: the
	// program's version is not yet accepted, and a file of the command may
	// hold a secret (a password file, an option file). It returns the first line
	// the program writes on its standard output, or on its standard error
	// when it writes nothing on its standard output, at most ProbeLine bytes. It answers a *MissingError when the program is
	// not found, and a *BlockedError when it is found but the system does
	// not let the tool start it.
	Probe(ctx context.Context, c engine.Command) (string, error)

	// Run runs c until the program ends or ctx ends (the program is then
	// stopped). Its standard input is in when c.Input is engine.StreamFile
	// (nothing otherwise); its standard output goes to out when c.Output is
	// engine.StreamFile, to log line by line when it is engine.StreamLog, and
	// nowhere otherwise; its standard error goes to log line by line. The
	// files c describes are readable by the tool's own account only and
	// exist only for the run. LocalRunner hands them as follows: on Linux
	// each is a file in memory (memfd_create), mode 0600, sealed against any
	// change, that the program inherits as a descriptor and is named by its
	// path /dev/fd/N; nothing of it is written to a file system, and the
	// runner closes its own copy as soon as the program has started. On
	// every other system each is a file of mode 0600 (on Windows, closed to
	// every other account by the data directory's access list) in the data
	// directory, under a name of the runner's own making (FileName with
	// EndingPrivate), removed before Run returns however the program ended;
	// one that a killed tool left behind is removed when the program next
	// starts (the app's data directory removes every OwnFile then). A
	// program that ends with a status other than 0 is answered with an
	// *ExitError; one that is not found with a *MissingError; one that is
	// found but that the system does not let the tool start with a
	// *BlockedError (LocalRunner tells it on Linux only). A program that
	// ends with status 0 without having taken all of in from its pipe (bytes
	// left in the pipe, or in not written to its end) is answered with an
	// *UnreadError, also where the system cannot tell (Unknown); LocalRunner
	// tells it on Linux and on Windows (feed). That is all the runner can
	// tell: that the program took every byte from its pipe, not that it ran
	// them. A program that takes the file into a buffer of its own, runs part
	// of it and ends with status 0 is not told apart from one that ran it
	// all. What the runner's answer rests on beyond that: a client program
	// that ends with status 0 has run what it took (the one early end known,
	// a client that stops at an empty statement following a copy's rows, is
	// refused by its driver's inspection of the file, not by the runner); and
	// the program does not hand its input to a child that outlives it (on a
	// normal end nothing ends such a child; the admitted programs do not do
	// this).
	Run(ctx context.Context, c engine.Command, in io.Reader, out io.Writer, log func(line string)) error
}

// ProbeLine bounds the line Probe returns.
const ProbeLine = 512

// MissingError says that a client program is not on the tool's machine.
type MissingError struct{ Program string }

func (e *MissingError) Error() string {
	return "the program " + e.Program + " was not found on this computer"
}

// BlockedError says that a client program is on the tool's machine, found
// where the runner looks for it, but that the system refused the tool the
// right to start it: nothing of the program ran. A service whose sandbox lets
// nothing but the tool itself be executed refuses it so (the release's own
// service unit, release/systemd/celikdbmanager.service), and so does a mount
// without the right to execute, or a file the tool's account may not run.
// Installing the program again changes nothing.
type BlockedError struct{ Program string }

func (e *BlockedError) Error() string {
	return "the program " + e.Program + " is on this computer, but the system did not let this tool start it"
}

// ExitError says that a client program ended with a status other than 0.
type ExitError struct {
	Program string
	Status  int
}

func (e *ExitError) Error() string {
	return "the program " + e.Program + " ended with status " + strconv.Itoa(e.Status)
}

// OldError says that a client program is older than the work needs.
type OldError struct {
	Program string
	// Found is the version the program said, Least the least the work
	// needs, both as dotted numbers; Found is "" when the program's answer
	// did not name a version the check could read.
	Found string
	Least string
	// Series names the least versions of the older release series that
	// would do as well (engine.VersionCheck.Series), "" when there are none.
	Series string
	Fix    engine.Text
}

func (e *OldError) Error() string {
	need := "version " + e.Least + " or newer is needed"
	if e.Series != "" {
		need += " (in an older release series: " + e.Series + " or a newer version of that series)"
	}
	if e.Found == "" {
		return "the program " + e.Program + " did not say a version this tool can read; " + need
	}
	return "the program " + e.Program + " is version " + e.Found + "; " + need
}

// seriesText names the least versions of the older release series.
func seriesText(series [][]int) string {
	parts := make([]string, len(series))
	for i, s := range series {
		parts[i] = dotted(s)
	}
	return strings.Join(parts, ", ")
}

// probeTime bounds a version probe.
const probeTime = 10 * time.Second

// CheckClient learns the version of the program a command names and refuses
// one that is missing (*MissingError, carrying the check's fix through
// MissingFix), one the system does not let the tool start (*BlockedError) or
// one older than c.Version.Least (*OldError).
func CheckClient(ctx context.Context, r Runner, c engine.Command) error {
	ctx, cancel := context.WithTimeout(ctx, probeTime)
	defer cancel()
	line, err := r.Probe(ctx, c)
	if err != nil {
		return err
	}
	found, ok := Version(line, c.Version)
	if !ok {
		return &OldError{Program: c.Program, Found: found, Least: dotted(c.Version.Least), Series: seriesText(c.Version.Series), Fix: c.Version.Fix}
	}
	return nil
}

// Version reads a program's first line against a version check: the version
// it names, as dotted numbers ("" when the line does not match), and whether it
// is at least the check's least version, or of one of its older release
// series (engine.VersionCheck.Series) at least that series' least.
func Version(line string, vc engine.VersionCheck) (string, bool) {
	re, err := regexp.Compile(vc.Pattern)
	if err != nil {
		return "", false
	}
	m := re.FindStringSubmatch(line)
	if m == nil || len(m) < 2 {
		return "", false
	}
	var nums []int
	for _, g := range m[1:] {
		if g == "" {
			break
		}
		n, err := strconv.Atoi(g)
		if err != nil {
			return "", false
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return "", false
	}
	if atLeast(nums, vc.Least) {
		return dotted(nums), true
	}
	for _, series := range vc.Series {
		if len(series) >= 2 && len(nums) >= len(series) && slices.Equal(nums[:len(series)-1], series[:len(series)-1]) &&
			atLeast(nums[len(series)-1:], series[len(series)-1:]) {
			return dotted(nums), true
		}
	}
	return dotted(nums), false
}

// atLeast compares two versions number by number; a missing number counts as 0.
func atLeast(have, least []int) bool {
	for i := 0; i < len(have) || i < len(least); i++ {
		var h, l int
		if i < len(have) {
			h = have[i]
		}
		if i < len(least) {
			l = least[i]
		}
		if h != l {
			return h > l
		}
	}
	return true
}

func dotted(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

// LocalRunner starts the client programs found on the tool's own machine.
type LocalRunner struct {
	// Dir is the programs' working directory and, on a system other than
	// Linux, the directory the command files go in: the program's data
	// directory, which is closed to every other account. The files get names
	// of the runner's own making (see FileName). On Linux nothing is written
	// in it (see Runner.Run).
	Dir string
	// Look finds a program by its name; when nil, the program is looked up
	// in the search path the program is given (searchPath), not in the
	// tool's own, on a system other than Windows; on Windows, where the
	// program is given its own directory as its path, exec.LookPath.
	Look func(program string) (string, error)
	// WaitDelay bounds the wait for the program's streams after it was
	// stopped; five seconds when zero.
	WaitDelay time.Duration
	// Home is the home directory the programs are given: one that does not
	// exist and that no program can make, so that no file of the person's
	// own home (a password file, a start-up file, a certificate) is read.
	// When empty it is /nonexistent on Unix systems, the name the systems
	// give the home of an account that has none, which an account other than
	// the system's own cannot make; on Windows, where no such name exists, it
	// must be given (the program gives a path under its held lock file, which
	// is a file, so nothing can be made beneath it), and a runner without one
	// runs nothing.
	Home string
}

// errNoHome refuses a run on Windows without a home directory to give.
var errNoHome = errors.New("the runner was given no home directory for the client programs")

func (r LocalRunner) home() (string, error) {
	switch {
	case r.Home != "":
		return r.Home, nil
	case runtime.GOOS == "windows":
		return "", errNoHome
	}
	return "/nonexistent", nil
}

func (r LocalRunner) find(program string) (string, error) {
	look := r.Look
	if look == nil {
		look = exec.LookPath
		if runtime.GOOS != "windows" {
			look = func(p string) (string, error) { return lookIn(searchPath, p) }
		}
	}
	path, err := look(program)
	if err != nil || path == "" {
		return "", &MissingError{Program: program}
	}
	return path, nil
}

// searchPath is the search path every program is given on a system other than
// Windows: the system's own directories, in this order. The program a command
// names is looked up in it as well, so that the program run is the one the
// search path the client is given would find, whatever the tool's own PATH
// holds.
var searchPath = []string{"/usr/local/bin", "/usr/bin", "/bin"}

// lookIn finds program in the first of dirs that holds a plain file of that
// name that some account may run, as a shell's search does.
func lookIn(dirs []string, program string) (string, error) {
	if strings.ContainsAny(program, `/\`) {
		return "", exec.ErrNotFound
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, program)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
			return path, nil
		}
	}
	return "", exec.ErrNotFound
}

// baseEnv is what every program gets beside the command's own variables: a
// search path of the system's own directories (searchPath), the C locale (the
// programs' messages in English, which the log shows as they are), and the
// home directory (see Home). On Windows a program needs its own directory on
// the path to find its libraries, and Go adds the system's root itself
// (os/exec).
func (r LocalRunner) baseEnv(program string) ([]string, error) {
	home, err := r.home()
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		return []string{"PATH=" + filepath.Dir(program), "HOME=" + home, "USERPROFILE=" + home, "APPDATA=" + home}, nil
	}
	return []string{"PATH=" + strings.Join(searchPath, ":"), "LC_ALL=C", "HOME=" + home}, nil
}

// Probe implements Runner.
func (r LocalRunner) Probe(ctx context.Context, c engine.Command) (string, error) {
	if err := engine.CheckCommand(c); err != nil {
		return "", err
	}
	args := make([]engine.Arg, len(c.Version.Args))
	for i, a := range c.Version.Args {
		args[i] = engine.Arg{Text: a}
	}
	c.Args = args
	// No file of the command, and no variable that names one (Runner.Probe).
	env := make([]engine.EnvVar, 0, len(c.Env))
	for _, e := range c.Env {
		if e.File == "" {
			env = append(env, e)
		}
	}
	c.Env, c.Files = env, nil
	cmd, handed, err := r.prepare(ctx, c)
	if err != nil {
		return "", err
	}
	defer handed.release()
	// The standard output is read first: a wrapper that picks the client
	// may write its own words on the standard error before the client
	// writes its version (a system's wrapper that picks one of several
	// installed versions of a client, on a machine that serves more than one
	// server, seen on the second lab machine). The standard error is read
	// when the standard output holds nothing.
	var out, errOut boundedBuffer
	out.limit, errOut.limit = 4096, 4096
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	cmd.WaitDelay = time.Second
	runErr := startTied(cmd, handed)
	if startRefused(runErr, cmd.Dir) {
		// Found, but the system did not let it start: not missing. (A probe
		// that started ends with an *exec.ExitError or a stop, never with
		// such an error: its streams are buffers that take every write.)
		return "", &BlockedError{Program: c.Program}
	}
	line := firstLine(out.Bytes())
	if line == "" {
		line = firstLine(errOut.Bytes())
	}
	if line == "" && runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			return "", &ExitError{Program: c.Program, Status: exit.ExitCode()}
		}
		return "", &MissingError{Program: c.Program}
	}
	return line, nil
}

// firstLine is the first line of b that holds more than blanks, cleaned for
// showing and cut at ProbeLine bytes.
func firstLine(b []byte) string {
	for _, l := range bytes.Split(b, []byte("\n")) {
		if s := Clean(string(l), ProbeLine); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// startTied runs cmd to its end, tied to the tool, closing the tool's copies
// of the handed files as soon as the program has started: the program holds
// its own copies of the descriptors then, so nothing of the files outlives
// it.
func startTied(cmd *exec.Cmd, handed *handedFiles) error {
	release := tieToTool(cmd)
	err := cmd.Start()
	handed.started()
	if err == nil {
		err = cmd.Wait()
	}
	release()
	return err
}

// prepare makes the program of c ready to start: found, given the runner's
// environment and c's, its files handed and its arguments made with their
// paths. The caller releases the handed files once the program has ended,
// however the run went.
func (r LocalRunner) prepare(ctx context.Context, c engine.Command) (*exec.Cmd, *handedFiles, error) {
	path, err := r.find(c.Program)
	if err != nil {
		return nil, nil, err
	}
	env, err := r.baseEnv(path)
	if err != nil {
		return nil, nil, err
	}
	handed, err := handFiles(r.Dir, c.Files)
	if err != nil {
		return nil, nil, fmt.Errorf("a file the program needs could not be made: %w", err)
	}
	files := handed.paths
	args := make([]string, len(c.Args))
	for i, a := range c.Args {
		args[i] = a.Text
		if a.File != "" {
			args[i] += files[a.File]
		}
	}
	for _, e := range c.Env {
		v := e.Value
		if e.File != "" {
			v += files[e.File]
		}
		env = append(env, e.Name+"="+v)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	cmd.Dir = r.Dir
	cmd.ExtraFiles = handed.extra
	return cmd, handed, nil
}

// Run implements Runner.
func (r LocalRunner) Run(ctx context.Context, c engine.Command, in io.Reader, out io.Writer, log func(string)) error {
	if err := engine.CheckCommand(c); err != nil {
		return err
	}
	cmd, handed, err := r.prepare(ctx, c)
	if err != nil {
		return err
	}
	defer handed.release()
	cmd.WaitDelay = r.WaitDelay
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 5 * time.Second
	}
	// The input goes through a pipe of the runner's own (feed), so that
	// the end of the run can tell whether the program read all of it.
	var input *feed
	if c.Input == engine.StreamFile && in != nil {
		input, err = newFeed()
		if err != nil {
			return fmt.Errorf("the program's input could not be made: %w", err)
		}
		cmd.Stdin = input.r
		input.start(in)
	}
	errLines := &lineWriter{emit: log}
	cmd.Stderr = errLines
	switch c.Output {
	case engine.StreamFile:
		cmd.Stdout = out
	case engine.StreamLog:
		outLines := &lineWriter{emit: log}
		cmd.Stdout = outLines
		defer outLines.flush()
	}
	runErr := startTied(cmd, handed)
	errLines.flush()
	var unread *UnreadError
	var feedErr error
	if input != nil {
		if cmd.Process == nil {
			// The program never started.
			input.abandon(true)
		} else {
			n, known, whole, srcErr := input.finish()
			switch {
			case srcErr != nil:
				feedErr = srcErr
			case !known:
				unread = &UnreadError{Program: c.Program, Unknown: true}
			case n > 0 || !whole:
				unread = &UnreadError{Program: c.Program, Unread: n}
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) {
		return &ExitError{Program: c.Program, Status: exit.ExitCode()}
	}
	switch {
	case cmd.Process == nil && startRefused(runErr, cmd.Dir):
		// Found, but the system did not let it start: nothing of it ran.
		// (A program that started may still end with such an error, from
		// the writer its output goes to: that is not a refused start.)
		return &BlockedError{Program: c.Program}
	case runErr != nil:
		return runErr
	case feedErr != nil:
		return feedErr
	case unread != nil:
		// The program ended well, but not after reading its whole input:
		// the run is not done (Runner.Run).
		return unread
	}
	return nil
}

// lineWriter hands what a program writes to emit one line at a time. A line
// longer than LogLine is handed in pieces.
type lineWriter struct {
	emit func(string)
	buf  []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.buf = append(w.buf, p...)
			if len(w.buf) >= LogLine {
				w.emit(string(w.buf))
				w.buf = w.buf[:0]
			}
			break
		}
		w.buf = append(w.buf, p[:i]...)
		w.emit(string(w.buf))
		w.buf = w.buf[:0]
		p = p[i+1:]
	}
	return n, nil
}

func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		w.emit(string(w.buf))
		w.buf = w.buf[:0]
	}
}

type boundedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room > 0 {
		if len(p) > room {
			b.Buffer.Write(p[:room])
		} else {
			b.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// Clean makes a text fit to show: valid UTF-8 (an invalid byte becomes
// U+FFFD), every control character a space, at most limit bytes cut at the
// start of a character.
func Clean(s string, limit int) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(s, "�") {
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		if b.Len()+utf8.RuneLen(r) > limit {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
