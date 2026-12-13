package transfer

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Limits bound the jobs of one sign-in. The program sets them; a request
// cannot raise them.
type Limits struct {
	// MaxFile bounds the file of an export, as stored, and a file sent for
	// import.
	MaxFile int64
	// MaxExpanded bounds what a compressed file sent for import expands to.
	MaxExpanded int64
	// ExportTime, InspectTime and ImportTime bound an export's run, an
	// inspection (with its checks) and an import's run.
	ExportTime, InspectTime, ImportTime time.Duration
	// Keep is how long a job is kept, with its file, once it has ended (or
	// is waiting for a file or a confirmation); it is then removed.
	Keep time.Duration
	// MaxJobs bounds the jobs kept in one sign-in, MaxWorking those
	// exporting, inspecting or importing at once.
	MaxJobs, MaxWorking int
	// MaxDisk bounds the bytes the files of the jobs of every sign-in
	// together hold on disk (Disk, Manager.UseDisk); a manager given no
	// shared Disk bounds its own files by it.
	MaxDisk int64
}

// DefaultLimits are the program's limits unless it is started with others.
var DefaultLimits = Limits{
	MaxFile:     1 << 30,
	MaxExpanded: 8 << 30,
	ExportTime:  time.Hour,
	InspectTime: 15 * time.Minute,
	ImportTime:  time.Hour,
	Keep:        time.Hour,
	MaxJobs:     8,
	MaxWorking:  2,
	MaxDisk:     4 << 30,
}

// Kind is what a job does.
type Kind string

const (
	KindExport Kind = "export"
	KindImport Kind = "import"
)

// State is where a job is.
type State string

const (
	// StateAwaitingFile: an import waits for its file.
	StateAwaitingFile State = "awaiting_file"
	// StateInspecting: an import's file is being read by the driver.
	StateInspecting State = "inspecting"
	// StateReady: an import's file was inspected and nothing refused it; it
	// waits for the person's confirmation.
	StateReady State = "ready"
	// StateRefused: an import's file, or the user it would run as, was
	// refused; nothing of it ran.
	StateRefused State = "refused"
	// StateRunning: the client program runs.
	StateRunning State = "running"
	// StateDone: the work ended well.
	StateDone State = "done"
	// StateFailed: the work failed; Failure says why.
	StateFailed State = "failed"
	// StateCancelled: the person stopped the work.
	StateCancelled State = "cancelled"
)

// Errors of the manager.
var (
	// ErrNoJob: no job of this sign-in has that identifier.
	ErrNoJob = errors.New("there is no such job")
	// ErrWrongState: the job is not in a state that allows the request.
	ErrWrongState = errors.New("the job is not in a state that allows this")
	// ErrTooManyJobs: the sign-in keeps as many jobs as it may.
	ErrTooManyJobs = errors.New("too many jobs are kept")
	// ErrTooManyWorking: as many jobs as may are working at once.
	ErrTooManyWorking = errors.New("too many jobs are working at once")
	// ErrWrongConfirmation: the confirmation is not the job's present one.
	ErrWrongConfirmation = errors.New("the confirmation is not this job's")
	// ErrTooLarge: a file passed its bound.
	ErrTooLarge = errors.New("the file is larger than the program allows")
	// ErrClosed: the manager was closed (the sign-in ended).
	ErrClosed = errors.New("the sign-in's jobs have ended")
	// ErrNotSupported: the connection's session does not offer the feature.
	ErrNotSupported = errors.New("the connection does not offer this")
	// ErrPlanChanged: the plan of an import is no longer the one confirmed.
	ErrPlanChanged = errors.New("the plan changed since it was shown")
)

// Opener starts calls on the engine session of the job's connection (see
// work.Call): a job's context ends with the connection's open work and with
// the sign-in. Start may sign in (a request the person made, an inspection
// right after a file came in); Work never does (the run of a program that was
// started a moment before on an open connection), so that work that outlives
// its request does not open a connection the person closed.
type Opener struct {
	Start, Work func(ctx context.Context) (*work.Call, error)
}

// Failure says why a job failed or was refused, in words the screens can show
// with their fix.
type Failure struct {
	// Code is one of the codes below, or an engine's code (engine.Code).
	Code    string
	Message string
	// State is the engine's own error code, where the failure is an
	// engine's.
	State string
	// Fix is a driver text that says what to do, where one is known.
	Fix engine.Text
	// Program, Found and Least name the client program and, for
	// CodeClientOld, the version it said and the least the work needs.
	Program, Found, Least string
	// Details are the driver's words with an engine's code (engine.Error.
	// Details: for engine.CodePrivileged, each way the user's rights reach
	// beyond the database), as the driver gave them; the API keeps the stable
	// ones only.
	Details []string
}

// The codes of a Failure besides the engines' own.
const (
	CodeClientMissing = "client_missing"
	// CodeClientBlocked: the client program is there, but the system did not
	// let the tool start it (*BlockedError); no fix of the driver goes with it.
	CodeClientBlocked = "client_blocked"
	CodeClientOld     = "client_old"
	CodeClientFailed  = "client_failed"
	CodeTooLarge      = "too_large"
	CodeTimeLimit     = "time_limit"
	CodeFileChanged   = "file_changed"
	CodeNotOpen       = "not_open"
	CodeEnded         = "sign_in_required"
	CodeRefused       = "refused"
	CodeInternal      = "internal_error"
)

// blockedMessage follows a BlockedError's words in its Failure: one case in
// which the system refuses the start (a service's sandbox, the release's own
// unit among them) and where the work runs in that case. It says nothing of
// the other causes (a file's permissions, a mount without the right to
// execute).
const blockedMessage = "; a service whose sandbox lets nothing but the tool itself be started refuses it so, " +
	"and the release's own service unit is one: under it export and import do not work, " +
	"and they work when a person starts the tool directly"

// FailureOf turns an error into a Failure. fix is the driver's text for a
// missing or older program; a program the system did not let the tool start
// gets none (installing it again changes nothing). No message here ever holds
// a value of a request: the tool's own words, or the engine's, which the
// drivers keep free of secrets.
func FailureOf(err error, fix engine.Text) *Failure {
	var (
		missing *MissingError
		blocked *BlockedError
		old     *OldError
		exit    *ExitError
		unread  *UnreadError
		ee      *engine.Error
	)
	switch {
	case errors.As(err, &missing):
		return &Failure{Code: CodeClientMissing, Program: missing.Program, Fix: fix,
			Message: "the program " + missing.Program + " is not installed on this computer, or not on its search path"}
	case errors.As(err, &blocked):
		return &Failure{Code: CodeClientBlocked, Program: blocked.Program, Message: blocked.Error() + blockedMessage}
	case errors.As(err, &old):
		return &Failure{Code: CodeClientOld, Program: old.Program, Found: old.Found, Least: old.Least, Fix: fix, Message: old.Error()}
	case errors.As(err, &exit):
		return &Failure{Code: CodeClientFailed, Program: exit.Program,
			Message: exit.Error() + "; what it said is in the job's log"}
	case errors.As(err, &unread):
		return &Failure{Code: CodeClientFailed, Program: unread.Program,
			Message: unread.Error() + "; what it said is in the job's log"}
	case errors.Is(err, ErrDiskFull):
		return &Failure{Code: CodeTooLarge, Message: ErrDiskFull.Error()}
	case errors.Is(err, ErrTooLarge):
		return &Failure{Code: CodeTooLarge, Message: ErrTooLarge.Error()}
	case errors.Is(err, context.DeadlineExceeded):
		return &Failure{Code: CodeTimeLimit, Message: "the work ran into its time limit and was stopped"}
	case errors.As(err, &ee):
		return &Failure{Code: string(ee.Code), State: ee.State, Message: work.EngineMessage(ee.Message), Details: ee.Details}
	case errors.Is(err, work.ErrNotOpen):
		return &Failure{Code: CodeNotOpen, Message: "the connection was closed while the work ran"}
	case errors.Is(err, work.ErrEnded), errors.Is(err, ErrClosed):
		return &Failure{Code: CodeEnded, Message: "the sign-in ended while the work ran"}
	case errors.Is(err, ErrNotSupported):
		return &Failure{Code: string(engine.CodeNotSupported), Message: ErrNotSupported.Error()}
	case errors.Is(err, errFileChanged):
		return &Failure{Code: CodeFileChanged, Message: errFileChanged.Error()}
	case errors.Is(err, ErrPlanChanged):
		return &Failure{Code: CodeRefused, Message: ErrPlanChanged.Error()}
	default:
		return &Failure{Code: CodeInternal, Message: "the tool failed to do this; nothing more is known"}
	}
}

// Plan is an import's plan as the person sees it before confirming: what will
// run, in which database, as which user, and what happens on a failure.
//
// Code is the driver's text (engine.ImportPlan.Code) that says the file holds
// code or statements the tool does not class, given when the inspection
// counted either (engine.Inspection.Code, Unknown), "" otherwise; Unknown is
// then true: the confirmation window asks for the run as it does for a change
// the tool cannot class, and From is the line from which nothing is claimed
// but the count of the statements (engine.Inspection.UnsureFrom). Atomic is
// the driver's claim, shown only for a plain file (engine.Inspection.Plain).
// InputEnd is what the program is given after the file, once the whole file
// was fed (engine.Command.InputEnd).
type Plan struct {
	Program  string   `json:"program"`
	Args     []string `json:"args"`
	Env      []string `json:"env"`
	InputEnd string   `json:"input_end"`
	Database []string `json:"database"`
	User     string   `json:"user"`
	Atomic   bool     `json:"atomic"`
	Note     string   `json:"note"`
	Code     string   `json:"code"`
	Unknown  bool     `json:"unknown"`
	From     int64    `json:"from"`
}

// ShowCommand writes a command as a person reads it: a file an argument or a
// variable names is written "<file>", never its content.
func ShowCommand(c engine.Command) (program string, args, env []string) {
	args = make([]string, 0, len(c.Args))
	for _, a := range c.Args {
		s := a.Text
		if a.File != "" {
			s += "<file>"
		}
		args = append(args, s)
	}
	env = make([]string, 0, len(c.Env))
	for _, e := range c.Env {
		s := e.Name + "=" + e.Value
		if e.File != "" {
			s += "<file>"
		}
		env = append(env, s)
	}
	return c.Program, args, env
}

// planOf is the plan shown for a driver's plan of the file inspected as insp.
// The plan described again at the run is shown from the same inspection, so
// that the two compare (digest).
func planOf(p engine.ImportPlan, db engine.Path, insp engine.Inspection) *Plan {
	program, args, env := ShowCommand(p.Command)
	plan := &Plan{Program: program, Args: args, Env: env, InputEnd: p.Command.InputEnd, Database: append([]string{}, db...),
		User: p.User, Atomic: p.Atomic && insp.Plain(), Note: string(p.Note)}
	if !insp.Plain() {
		plan.Code, plan.Unknown, plan.From = string(p.Code), true, max(insp.UnsureFrom, 1)
	}
	return plan
}

// checkPlanTexts refuses a plan whose words are not texts the driver ships, in
// every language, under its own name: the note and the words on code are
// always given (engine.ImportPlan).
func checkPlanTexts(d engine.Driver, p engine.ImportPlan) error {
	id := d.Info().ID
	texts := d.Texts()
	for _, key := range []engine.Text{p.Note, p.Code} {
		ok := strings.HasPrefix(string(key), id+".")
		for _, lang := range engine.Languages {
			ok = ok && strings.TrimSpace(texts[lang][key]) != ""
		}
		if !ok {
			return fmt.Errorf("the driver described a plan with the text %q, which it does not ship", key)
		}
	}
	return nil
}

func (p *Plan) digest() string {
	data, _ := json.Marshal(p)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// FileInfo is a job's file.
type FileInfo struct {
	// Name is the name a download offers: of the tool's own making.
	Name       string
	Size       int64
	SHA256     string
	Compressed bool
}

// Info is what is known of a job at one moment.
type Info struct {
	ID         string
	Kind       Kind
	Connection string
	Database   engine.Path
	State      State
	Created    time.Time
	Started    time.Time
	Ended      time.Time
	Expires    time.Time
	// Bytes is what was written (an export) or fed to the program (an
	// import) so far; Total is the import file's size, 0 for an export.
	Bytes, Total int64
	File         *FileInfo
	Log          []string
	LogCut       int64
	Failure      *Failure
	Inspection   *engine.Inspection
	Plan         *Plan
	// Confirmation is what a run of a ready import must carry.
	Confirmation string
	// The export's choices.
	Tables   []engine.Ref
	Content  engine.Content
	Compress bool
	Options  map[string]string
}

type job struct {
	info   Info
	log    Log
	path   string // the file on disk, "" when none
	gz     bool   // an import file that is compressed
	req    engine.ImportRequest
	export engine.ExportRequest
	digest string // the confirmed plan's digest
	fix    engine.Text
	// cancel ends the job's work (errCancelled when the person stops it);
	// done is closed when the work has ended. Both are nil while no work
	// is started for the job.
	cancel context.CancelCauseFunc
	done   chan struct{}
	// bytes is updated while the program runs, outside the manager's lock.
	bytes counter
	// readers counts the downloads of the file that are open; a file the job
	// lets go of while one is open is removed when the last is closed
	// (orphan), since a system may refuse to remove a file that is open.
	readers int
	orphan  string
	// held is what the job's file holds of the manager's Disk, taken as it
	// is written; orphanHeld what the orphan holds until it is removed.
	held       counter
	orphanHeld int64
}

// jobContext is the context of a job's work: it ends after limit
// (context.DeadlineExceeded) or when cancel is called (its cause).
func jobContext(limit time.Duration) (context.Context, context.CancelCauseFunc) {
	base, cancel := context.WithCancelCause(context.Background())
	ctx, stop := context.WithTimeout(base, limit)
	return ctx, func(cause error) {
		cancel(cause)
		stop()
	}
}

type counter struct {
	mu sync.Mutex
	n  int64
}

func (c *counter) add(n int64) {
	c.mu.Lock()
	c.n += n
	c.mu.Unlock()
}

func (c *counter) get() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// take returns the count and sets it to zero.
func (c *counter) take() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.n
	c.n = 0
	return n
}

// Manager holds the jobs of one sign-in. A job is reached only through the
// manager of the sign-in that started it, by its random identifier.
type Manager struct {
	dir    string
	runner Runner
	limits Limits
	now    func() time.Time
	disk   *Disk

	mu     sync.Mutex
	closed bool
	jobs   map[string]*job
}

// NewManager returns the job manager of one sign-in. Its files go in dir.
func NewManager(dir string, runner Runner, limits Limits, now func() time.Time) *Manager {
	if now == nil {
		now = time.Now
	}
	return &Manager{dir: dir, runner: runner, limits: limits, now: now, jobs: make(map[string]*job), disk: NewDisk(limits.MaxDisk)}
}

// UseDisk makes the manager bound its files by d, shared with the managers of
// the program's other sign-ins, in place of a bound of its own. It is called
// before the manager keeps any job.
func (m *Manager) UseDisk(d *Disk) *Manager {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disk = d
	return m
}

// dropFileLocked removes a job's file and gives back what it held of the
// disk. m.mu is held.
func (m *Manager) dropFileLocked(j *job) {
	if j.path != "" {
		_ = os.Remove(j.path)
		j.path = ""
	}
	m.disk.give(j.held.take())
}

// Limits returns the manager's limits.
func (m *Manager) Limits() Limits { return m.limits }

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// add keeps a new job, within MaxJobs; working says it starts working now
// (within MaxWorking).
func (m *Manager) add(j *job, working bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	m.sweepLocked()
	if len(m.jobs) >= m.limits.MaxJobs {
		return ErrTooManyJobs
	}
	if working && m.workingLocked() >= m.limits.MaxWorking {
		return ErrTooManyWorking
	}
	m.jobs[j.info.ID] = j
	return nil
}

func (m *Manager) workingLocked() int {
	n := 0
	for _, j := range m.jobs {
		if j.info.State == StateRunning || j.info.State == StateInspecting {
			n++
		}
	}
	return n
}

func newJob(m *Manager, kind Kind, conn string, db engine.Path) *job {
	now := m.now()
	return &job{info: Info{ID: randomID(), Kind: kind, Connection: conn, Database: append(engine.Path{}, db...),
		Created: now, Expires: now.Add(m.limits.Keep)}}
}

func transfers(call *work.Call, f engine.Feature) (engine.Transfers, error) {
	t, ok := call.Session.(engine.Transfers)
	if !ok || !call.Session.Features().Has(f) {
		return nil, ErrNotSupported
	}
	return t, nil
}

// Export starts an export. The command is described and the client program
// checked within ctx (the request's), so that a refusal is answered at once;
// the program then runs in the background under its own time limit, as a call
// on the connection (open), so that it ends with the connection's open work
// and with the sign-in.
func (m *Manager) Export(ctx context.Context, conn string, open Opener, req engine.ExportRequest, compress bool) (Info, error) {
	call, err := open.Start(ctx)
	if err != nil {
		return Info{}, err
	}
	t, err := transfers(call, engine.TransferExport)
	if err == nil {
		req, err = CheckExport(call.Driver, req)
	}
	if err != nil {
		call.Done()
		return Info{}, err
	}
	cmd, err := t.Export(call.Ctx, req)
	if err != nil {
		err = &DriverError{Err: err}
	}
	if cut := call.Interrupted(); cut != nil {
		err = cut
	}
	call.Done()
	if err != nil {
		return Info{}, err
	}
	if err := engine.CheckCommand(cmd); err != nil || cmd.Output != engine.StreamFile || cmd.Input != engine.StreamNone {
		return Info{}, fmt.Errorf("the driver described a command this tool does not run: %v", err)
	}
	if err := CheckClient(ctx, m.runner, cmd); err != nil {
		return Info{}, &clientError{err: err, fix: cmd.Version.Fix}
	}
	j := newJob(m, KindExport, conn, req.Database)
	j.export = req
	j.info.Tables = append([]engine.Ref{}, req.Tables...)
	j.info.Content = req.Content
	j.info.Compress = compress
	j.info.Options = req.Options
	j.info.State = StateRunning
	j.info.Started = j.info.Created
	j.fix = cmd.Version.Fix
	jctx, cancel := jobContext(m.limits.ExportTime)
	j.cancel, j.done = cancel, make(chan struct{})
	if err := m.add(j, true); err != nil {
		cancel(nil)
		return Info{}, err
	}
	go m.runExport(jctx, j, open, cmd, compress)
	return m.Get(j.info.ID)
}

// DriverError carries an error a driver returned, so that the answer treats it
// as a driver's: an *engine.Error is passed on, anything else is not (its text
// was never checked to be free of secrets).
type DriverError struct{ Err error }

func (e *DriverError) Error() string { return e.Err.Error() }
func (e *DriverError) Unwrap() error { return e.Err }

// clientError carries a client check's error with the driver's fix.
type clientError struct {
	err error
	fix engine.Text
}

func (e *clientError) Error() string { return e.err.Error() }
func (e *clientError) Unwrap() error { return e.err }

// ClientFailure turns the error of a refused start into a Failure, when it is
// one about the client program.
func ClientFailure(err error) (*Failure, bool) {
	var ce *clientError
	if errors.As(err, &ce) {
		return FailureOf(ce.err, ce.fix), true
	}
	return nil, false
}

func (m *Manager) runExport(ctx context.Context, j *job, open Opener, cmd engine.Command, compress bool) {
	defer close(j.done)
	defer j.cancel(nil)
	err := func() error {
		call, err := open.Work(ctx)
		if err != nil {
			return err
		}
		defer call.Done()
		ending := EndingSQL
		if compress {
			ending = EndingGzip
		}
		f, err := Create(m.dir, ending)
		if err != nil {
			return err
		}
		m.mu.Lock()
		j.path = f.Name()
		m.mu.Unlock()
		sink := &fileSink{f: f, limit: m.limits.MaxFile, h: sha256.New(), count: &j.bytes, disk: m.disk, held: &j.held}
		var out io.Writer = sink
		var gz *gzip.Writer
		if compress {
			gz = gzip.NewWriter(sink)
			out = gz
		}
		bw := bufio.NewWriterSize(out, 256<<10)
		runCtx, stop := context.WithCancel(call.Ctx)
		sink.over = stop
		err = m.runner.Run(runCtx, cmd, nil, bw, j.log.Add)
		stop()
		if sink.err != nil {
			err = sink.err
		}
		if cut := call.Interrupted(); cut != nil {
			err = cut
		}
		if err == nil {
			err = bw.Flush()
		}
		if err == nil && gz != nil {
			err = gz.Close()
		}
		if err == nil && sink.err != nil {
			err = sink.err
		}
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		name := "export-" + j.info.ID[:12] + ending
		m.mu.Lock()
		j.info.File = &FileInfo{Name: name, Size: sink.n, SHA256: hex.EncodeToString(sink.h.Sum(nil)), Compressed: compress}
		m.mu.Unlock()
		return nil
	}()
	m.finish(j, ctx, err)
}

// finish ends a job that ran: done, cancelled or failed. A job that did not
// end well leaves no file behind.
func (m *Manager) finish(j *job, ctx context.Context, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	j.info.Ended = now
	j.info.Expires = now.Add(m.limits.Keep)
	j.info.Bytes = j.bytes.get()
	switch {
	case err == nil:
		j.info.State = StateDone
	case engine.CodeOf(err) == engine.CodeNotStopped:
		// A stop that could not be confirmed on the server: the job does
		// not say it was stopped.
		j.info.State = StateFailed
		j.info.Failure = FailureOf(err, j.fix)
	case errors.Is(context.Cause(ctx), errCancelled):
		j.info.State = StateCancelled
	default:
		j.info.State = StateFailed
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, work.ErrEnded) && !errors.Is(err, work.ErrNotOpen) {
			err = context.DeadlineExceeded
		}
		j.info.Failure = FailureOf(err, j.fix)
	}
	if j.info.State != StateDone || j.info.Kind == KindImport || m.closed {
		// An import's file is not needed once it ran; an export's only
		// when it ended well, and not once the sign-in's jobs are closed
		// (Close no longer holds the job).
		m.dropFileLocked(j)
		if j.info.Kind == KindExport {
			j.info.File = nil
		}
	}
}

// errCancelled is the cause a job's context ends with when the person stops
// it.
var errCancelled = errors.New("stopped by the person")

// fileSink writes a job's file: it counts, hashes and bounds what passes.
type fileSink struct {
	f     *os.File
	h     hash.Hash
	n     int64
	limit int64
	count *counter
	err   error
	over  func()
	// disk is the bound of the files of every sign-in; held counts what
	// this file took of it.
	disk *Disk
	held *counter
}

func (s *fileSink) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	if s.n+int64(len(p)) > s.limit {
		s.err = ErrTooLarge
	} else if !s.disk.take(int64(len(p))) {
		s.err = ErrDiskFull
	}
	if s.err != nil {
		if s.over != nil {
			s.over()
		}
		return 0, s.err
	}
	s.held.add(int64(len(p)))
	n, err := s.f.Write(p)
	s.h.Write(p[:n])
	s.n += int64(n)
	s.count.add(int64(n))
	if err != nil {
		s.err = err
	}
	return n, err
}

// NewImport keeps a new import job that waits for its file, once the
// connection's session offers imports and the request fits its driver.
func (m *Manager) NewImport(ctx context.Context, conn string, open Opener, req engine.ImportRequest) (Info, error) {
	call, err := open.Start(ctx)
	if err != nil {
		return Info{}, err
	}
	_, err = transfers(call, engine.TransferImport)
	if err == nil {
		req, err = CheckImport(call.Driver, req)
	}
	if cut := call.Interrupted(); cut != nil {
		err = cut
	}
	call.Done()
	if err != nil {
		return Info{}, err
	}
	j := newJob(m, KindImport, conn, req.Database)
	j.req = req
	j.req.Nonce = ""
	// The run's time limit, which the driver gives the client's session on
	// the server as well (engine.ImportRequest.TimeLimit).
	j.req.TimeLimit = m.limits.ImportTime
	j.info.Options = req.Options
	j.info.State = StateAwaitingFile
	if err := m.add(j, false); err != nil {
		return Info{}, err
	}
	return m.Get(j.info.ID)
}

// Upload takes an import job's file from body, at most MaxFile bytes, and then
// inspects it in the background. A file that does not arrive whole leaves
// nothing behind, and the job waits for a file again.
func (m *Manager) Upload(id string, body io.Reader, open Opener) (Info, error) {
	m.mu.Lock()
	j := m.jobs[id]
	switch {
	case m.closed:
		m.mu.Unlock()
		return Info{}, ErrClosed
	case j == nil:
		m.mu.Unlock()
		return Info{}, ErrNoJob
	case j.info.State != StateAwaitingFile:
		m.mu.Unlock()
		return Info{}, ErrWrongState
	case m.workingLocked() >= m.limits.MaxWorking:
		m.mu.Unlock()
		return Info{}, ErrTooManyWorking
	}
	// Taken while the file arrives, so that two uploads to one job cannot
	// both write.
	j.info.State = StateInspecting
	m.mu.Unlock()

	f, err := Create(m.dir, EndingUpload)
	if err == nil {
		sink := &fileSink{f: f, limit: m.limits.MaxFile, h: sha256.New(), count: &counter{}, disk: m.disk, held: &j.held}
		_, err = io.Copy(sink, body)
		if sink.err != nil {
			err = sink.err
		}
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil && sink.n == 0 {
			err = ErrEmpty
		}
		if err == nil {
			gz, gerr := isGzip(f.Name())
			if gerr != nil {
				err = gerr
			}
			m.mu.Lock()
			// The nonce is made once the file is in, so that the file
			// cannot know it (engine.ImportRequest).
			j.req.Nonce = randomID()
			j.path, j.gz = f.Name(), gz
			j.info.Total = sink.n
			j.info.File = &FileInfo{Name: "import-" + j.info.ID[:12], Size: sink.n, SHA256: hex.EncodeToString(sink.h.Sum(nil)), Compressed: gz}
			m.mu.Unlock()
		}
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}
	if err != nil {
		m.mu.Lock()
		m.disk.give(j.held.take())
		j.path, j.info.File = "", nil
		if !m.closed {
			j.info.State = StateAwaitingFile
		}
		m.mu.Unlock()
		return Info{}, err
	}
	ctx, cancel := jobContext(m.limits.InspectTime)
	m.mu.Lock()
	if m.closed {
		cancel(nil)
		m.dropFileLocked(j)
		m.mu.Unlock()
		return Info{}, ErrClosed
	}
	j.cancel, j.done = cancel, make(chan struct{})
	j.info.Started = m.now()
	m.mu.Unlock()
	go m.inspect(ctx, j, open)
	return m.Get(id)
}

// ErrEmpty is answered for a file sent with no bytes.
var ErrEmpty = errors.New("the file is empty")

func isGzip(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, 2)
	n, _ := io.ReadFull(f, head)
	return n == 2 && head[0] == 0x1f && head[1] == 0x8b, nil
}

// openFile opens an import job's file for reading, expanded when it is
// compressed and bounded by MaxExpanded.
func (m *Manager) openFile(j *job) (io.Reader, func(), error) {
	return m.openFileWith(j, nil)
}

// openFileWith is openFile, the stored bytes read also written to seen (when
// not nil).
func (m *Manager) openFileWith(j *job, seen io.Writer) (io.Reader, func(), error) {
	f, err := os.Open(j.path)
	if err != nil {
		return nil, nil, err
	}
	var r io.Reader = f
	if seen != nil {
		r = io.TeeReader(f, seen)
	}
	closeAll := func() { _ = f.Close() }
	if j.gz {
		zr, err := gzip.NewReader(r)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		r = &boundedReader{r: zr, left: m.limits.MaxExpanded}
		closeAll = func() { _ = zr.Close(); _ = f.Close() }
	}
	return r, closeAll, nil
}

type boundedReader struct {
	r    io.Reader
	left int64
}

// Read hands on at most left bytes in all. It asks the expanded stream for
// one byte more than is left, so a file that expands to exactly the bound
// ends with the stream's own end, and a byte past the bound refuses the file
// (and every read after it).
func (b *boundedReader) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, ErrTooLarge
	}
	if len(p) == 0 {
		return 0, nil
	}
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.r.Read(p)
	if int64(n) > b.left {
		b.left = -1
		return 0, ErrTooLarge
	}
	b.left -= int64(n)
	return n, err
}

func (m *Manager) inspect(ctx context.Context, j *job, open Opener) {
	defer close(j.done)
	defer j.cancel(nil)
	var fix engine.Text
	insp, plan, err := func() (*engine.Inspection, *engine.ImportPlan, error) {
		call, err := open.Start(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer call.Done()
		t, err := transfers(call, engine.TransferImport)
		if err != nil {
			return nil, nil, err
		}
		r, closeFile, err := m.openFile(j)
		if err != nil {
			return nil, nil, err
		}
		insp, err := t.Inspect(call.Ctx, j.req, r)
		closeFile()
		if cut := call.Interrupted(); cut != nil {
			return nil, nil, cut
		}
		if err != nil {
			return nil, nil, err
		}
		insp = boundInspection(insp)
		if len(insp.Refusals) > 0 {
			return &insp, nil, nil
		}
		plan, err := t.Import(call.Ctx, j.req)
		if cut := call.Interrupted(); cut != nil {
			return &insp, nil, cut
		}
		if err != nil {
			return &insp, nil, err
		}
		if err := checkImportCommand(plan.Command); err != nil {
			return &insp, nil, err
		}
		if err := checkPlanTexts(call.Driver, plan); err != nil {
			return &insp, nil, err
		}
		fix = plan.Command.Version.Fix
		if err := CheckClient(call.Ctx, m.runner, plan.Command); err != nil {
			return &insp, &plan, err
		}
		return &insp, &plan, nil
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	j.info.Inspection = insp
	j.info.Expires = now.Add(m.limits.Keep)
	refused := insp != nil && len(insp.Refusals) > 0
	switch {
	case errors.Is(context.Cause(ctx), errCancelled), m.closed:
		j.info.State = StateCancelled
	case err == nil && refused:
		j.info.State = StateRefused
		j.info.Failure = &Failure{Code: CodeRefused, Message: "the file does something this tool does not run; the refusals name the lines"}
	case err == nil:
		j.info.State = StateReady
		j.info.Plan = planOf(*plan, j.info.Database, *insp)
		j.digest = j.info.Plan.digest()
		j.info.Confirmation = randomID()
	case engine.CodeOf(err) == engine.CodePrivileged:
		j.info.State = StateRefused
		j.info.Failure = FailureOf(err, "")
	default:
		j.info.State = StateFailed
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = context.DeadlineExceeded
		}
		j.fix = fix
		j.info.Failure = FailureOf(err, fix)
	}
	if j.info.State != StateReady {
		j.info.Ended = now
		m.dropFileLocked(j)
	}
}

func checkImportCommand(c engine.Command) error {
	if err := engine.CheckCommand(c); err != nil {
		return fmt.Errorf("the driver described a command this tool does not run: %v", err)
	}
	if c.Input != engine.StreamFile || c.Output == engine.StreamFile {
		return errors.New("the driver described a command this tool does not run")
	}
	return nil
}

// boundInspection holds a driver's inspection to the contract's bounds.
func boundInspection(in engine.Inspection) engine.Inspection {
	if len(in.Kinds) > engine.MaxInspectionKinds {
		in.Kinds, in.KindsCut = in.Kinds[:engine.MaxInspectionKinds], true
	}
	if len(in.Refusals) > engine.MaxRefusals {
		in.Refusals, in.RefusalsCut = in.Refusals[:engine.MaxRefusals], true
	}
	for i := range in.Refusals {
		in.Refusals[i].Excerpt = Clean(in.Refusals[i].Excerpt, engine.RefusalExcerpt)
	}
	for i := range in.Kinds {
		in.Kinds[i].Words = Clean(in.Kinds[i].Words, 64)
	}
	if len(in.Blank) > engine.MaxBlankLines {
		// More lines to blank than the contract allows: not run.
		in.Refusals = append(in.Refusals, engine.Refusal{Line: in.Blank[engine.MaxBlankLines], Rule: engine.RefuseUnknown})
		in.Blank = in.Blank[:engine.MaxBlankLines]
	}
	sort.Slice(in.Blank, func(a, b int) bool { return in.Blank[a] < in.Blank[b] })
	return in
}

// Run runs a ready import whose confirmation is the one given. The plan is
// described again, which checks the user's rights again; when it is not the
// one confirmed, nothing runs, the job shows the new plan with a new
// confirmation, and ErrPlanChanged is answered. The file is checked to be the
// one inspected while it is fed.
func (m *Manager) Run(ctx context.Context, id, confirmation string, open Opener) (Info, error) {
	m.mu.Lock()
	j := m.jobs[id]
	switch {
	case m.closed:
		m.mu.Unlock()
		return Info{}, ErrClosed
	case j == nil:
		m.mu.Unlock()
		return Info{}, ErrNoJob
	case j.info.State != StateReady:
		m.mu.Unlock()
		return Info{}, ErrWrongState
	case confirmation == "" || subtle.ConstantTimeCompare([]byte(confirmation), []byte(j.info.Confirmation)) != 1:
		m.mu.Unlock()
		return Info{}, ErrWrongConfirmation
	case m.workingLocked() >= m.limits.MaxWorking:
		m.mu.Unlock()
		return Info{}, ErrTooManyWorking
	}
	// The confirmation is spent here, whatever happens next. The job's
	// context starts now, so that Cancel stops the checks below as well.
	j.info.Confirmation = ""
	j.info.State = StateRunning
	jctx, cancel := jobContext(m.limits.ImportTime)
	done := make(chan struct{})
	j.cancel, j.done = cancel, done
	req, digest, db := j.req, j.digest, j.info.Database
	var insp engine.Inspection
	if j.info.Inspection != nil {
		insp = *j.info.Inspection
	}
	m.mu.Unlock()

	// back ends a run that did not start: the job is ready again with a new
	// confirmation (and, where the plan changed, the new plan), refused when
	// its user may not run imports, or cancelled when the person stopped it.
	back := func(err error, shown *Plan) (Info, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		defer close(done)
		defer cancel(nil)
		switch {
		case errors.Is(context.Cause(jctx), errCancelled), m.closed:
			j.info.State = StateCancelled
			j.info.Ended = m.now()
		case engine.CodeOf(err) == engine.CodePrivileged:
			j.info.State = StateRefused
			j.info.Failure = FailureOf(err, "")
			j.info.Ended = m.now()
		default:
			j.info.State = StateReady
			if shown != nil {
				j.info.Plan = shown
				j.digest = shown.digest()
			}
			j.info.Confirmation = randomID()
			return Info{}, err
		}
		j.info.Expires = m.now().Add(m.limits.Keep)
		m.dropFileLocked(j)
		return Info{}, err
	}
	call, err := open.Start(mergeCtx(ctx, jctx))
	if err != nil {
		return back(err, nil)
	}
	t, err := transfers(call, engine.TransferImport)
	if err != nil {
		call.Done()
		return back(err, nil)
	}
	plan, err := t.Import(call.Ctx, req)
	if err != nil {
		err = &DriverError{Err: err}
	}
	if cut := call.Interrupted(); cut != nil {
		err = cut
	}
	call.Done()
	if err == nil {
		err = checkImportCommand(plan.Command)
	}
	if err == nil {
		err = checkPlanTexts(call.Driver, plan)
	}
	if err != nil {
		return back(err, nil)
	}
	shown := planOf(plan, db, insp)
	if shown.digest() != digest {
		return back(ErrPlanChanged, shown)
	}
	if err := CheckClient(mergeCtx(ctx, jctx), m.runner, plan.Command); err != nil {
		return back(&clientError{err: err, fix: plan.Command.Version.Fix}, nil)
	}
	m.mu.Lock()
	if m.closed || jctx.Err() != nil {
		m.mu.Unlock()
		return back(ErrClosed, nil)
	}
	j.info.Started = m.now()
	j.fix = plan.Command.Version.Fix
	m.mu.Unlock()
	go m.runImport(jctx, j, open, req, plan.Command)
	return m.Get(id)
}

// mergeCtx is a context that ends when either ends. Its resources are freed
// when either ends.
func mergeCtx(a, b context.Context) context.Context {
	ctx, cancel := context.WithCancelCause(a)
	stop := context.AfterFunc(b, func() { cancel(context.Cause(b)) })
	context.AfterFunc(ctx, func() { stop() })
	return ctx
}

func (m *Manager) runImport(ctx context.Context, j *job, open Opener, req engine.ImportRequest, cmd engine.Command) {
	defer close(j.done)
	defer j.cancel(nil)
	var stopErr error
	err := func() error {
		call, err := open.Work(ctx)
		if err != nil {
			return err
		}
		defer call.Done()
		// The file is read once before it is fed, to see that it is still
		// the one inspected: the data directory is the program's own, and
		// this guards against what slipped past that.
		if sum, err := fileSum(j.path); err != nil {
			return err
		} else if sum != j.info.File.SHA256 {
			return errFileChanged
		}
		// What is fed is counted and hashed again, so that the end of the
		// input (engine.Command.InputEnd) follows only the whole file as
		// it was inspected.
		fed := &fedFile{h: sha256.New(), count: &j.bytes}
		r, closeFile, err := m.openFileWith(j, fed)
		if err != nil {
			return err
		}
		defer closeFile()
		blank := &blanker{r: bufio.NewReaderSize(r, 256<<10), blank: j.info.Inspection.Blank, line: 1}
		in := &endAfter{r: blank, end: cmd.InputEnd, whole: func() bool {
			return fed.n == j.info.Total && hex.EncodeToString(fed.h.Sum(nil)) == j.info.File.SHA256
		}}
		// The program runs under a context of its own, ended only once the
		// stop was asked of the server: a stop or the time limit first asks
		// the driver to end the client's session while the client still
		// runs (so that the driver can tell a session it found and ended
		// from one it could not find), and only then ends the program.
		runCtx, kill := context.WithCancel(context.WithoutCancel(call.Ctx))
		defer kill()
		// The driver's answer to a stop stands whenever the stop was asked
		// while the program still ran, however the program ended after it:
		// the driver's own end of the client's session also ends the
		// program, by itself and with an error of its own, while what the
		// session ran may still be on the server. Only a program that had
		// ended before the stop was asked is not stopped, so its end is
		// told by the order of the two events, not by its error. (A program
		// that ends by itself just as the stop is asked may leave the stop
		// nothing to find: the job then says the end was not confirmed,
		// never that it was.)
		//
		// The sign-in or the connection's open work may end under the
		// import as well (the call's context ends, the job's does not).
		// The program alone ended would leave what it runs on the
		// server running (a statement of a server that runs on without
		// its client until its time limit), so the stop is asked then
		// too, through the session this call holds: the session is not
		// closed before the call is done (work.Call), while a new call
		// would no longer be given one.
		var (
			order sync.Mutex
			ended bool
		)
		stopped := make(chan struct{})
		waitStop := context.AfterFunc(call.Ctx, func() {
			defer close(stopped)
			defer kill()
			order.Lock()
			over := ended
			order.Unlock()
			switch {
			case over:
			case ctx.Err() == nil:
				stopErr = stopThrough(call, req)
				if stopErr == nil {
					j.log.Add("the sign-in or the connection ended while the import ran; the server was asked to end the import's statement")
				}
			default:
				stopErr = m.stopOnServer(j, open, req)
			}
		})
		err = m.runner.Run(runCtx, cmd, in, nil, j.log.Add)
		order.Lock()
		ended = true
		order.Unlock()
		if !waitStop() {
			<-stopped
		}
		if cut := call.Interrupted(); cut != nil {
			return cut
		}
		if ctx.Err() != nil && err != nil {
			// The program was ended by the stop: its own error says
			// nothing more.
			err = ctx.Err()
		}
		switch {
		case err != nil:
		case blank.err != nil && !errors.Is(blank.err, io.EOF):
			return blank.err
		case cmd.InputEnd != "" && !in.ended:
			// The end of the input was never taken from the file's
			// reader: the file was not fed whole. (That the program
			// took what was fed from its pipe, the end included, is
			// the runner's to tell: *UnreadError.)
			return errNotFedWhole
		case !in.eof:
			// The file was not read to its end from its store, so it
			// was not fed whole. That the program took all that was
			// fed from its pipe is the runner's to tell (*UnreadError,
			// answered as err above), and that is all it tells, not
			// that the program ran it (Runner.Run says what that rests
			// on): the end of the file's reader says only what was
			// written into the program's pipe.
			return errNotFedAll
		case !in.wasWhole:
			// What was fed was not the file inspected.
			return errFileChanged
		}
		return err
	}()
	if stopErr != nil {
		// What the client ran on the server could not be confirmed ended:
		// the job says that, not that it was stopped.
		j.log.Add("the import's statement could not be confirmed ended on the server (" + FailureOf(stopErr, "").Message +
			"); the server ends it at its own time limit")
		err = stopErr
	}
	m.finish(j, ctx, err)
}

// stopWait bounds the stop of an import's statement on the server.
const stopWait = 10 * time.Second

// stopOnServer ends, through the driver's own connection, what the import's
// client runs on the server when a stop or the time limit came while the
// client still ran (engine.Transfers.StopImport); the client is ended after
// it. When the driver could not end or could not find the client's session,
// it answers engine.CodeNotStopped: what the client ran was not confirmed
// stopped (unless the client turns out to have ended by itself, runImport),
// and the limit the driver gave the client's session on the server
// (engine.ImportRequest.TimeLimit) stands behind it.
func (m *Manager) stopOnServer(j *job, open Opener, req engine.ImportRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), stopWait)
	defer cancel()
	err := func() error {
		call, err := open.Work(ctx)
		if err != nil {
			return err
		}
		defer call.Done()
		t, err := transfers(call, engine.TransferImport)
		if err != nil {
			return err
		}
		return t.StopImport(call.Ctx, req)
	}()
	return notStopped(err)
}

// stopThrough asks the stop of stopOnServer through the session of call, the
// import's own, whose context has ended (the sign-in or the connection's open
// work ended): under a context of its own, bounded by stopWait.
func stopThrough(call *work.Call, req engine.ImportRequest) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(call.Ctx), stopWait)
	defer cancel()
	t, err := transfers(call, engine.TransferImport)
	if err == nil {
		err = t.StopImport(ctx, req)
	}
	return notStopped(err)
}

// notStopped answers a stop that failed with engine.CodeNotStopped.
func notStopped(err error) error {
	if err == nil || engine.CodeOf(err) == engine.CodeNotStopped {
		return err
	}
	return &engine.Error{Code: engine.CodeNotStopped, Position: -1,
		Message: "the import's statement could not be confirmed ended on the server: " + FailureOf(err, "").Message}
}

var (
	errFileChanged = errors.New("the file is no longer the one inspected")
	errNotFedWhole = errors.New("the program ended before the whole file was fed to it; nothing of the file was committed")
	errNotFedAll   = errors.New("the program ended before the whole file was fed to it")
)

// fedFile counts and hashes the stored bytes of a file as they are read.
type fedFile struct {
	h     hash.Hash
	n     int64
	count *counter
}

func (f *fedFile) Write(p []byte) (int, error) {
	f.h.Write(p)
	f.n += int64(len(p))
	f.count.add(int64(len(p)))
	return len(p), nil
}

// endAfter feeds r, and then end, but only when whole reports, at the end of
// r, that what r gave was the whole file as it was inspected. eof reports
// that r was read to its end, wasWhole what whole reported then, and ended
// that end was fed to its last byte.
type endAfter struct {
	r        io.Reader
	end      string
	whole    func() bool
	rest     *strings.Reader
	eof      bool
	wasWhole bool
	ended    bool
	closed   bool
}

func (e *endAfter) Read(p []byte) (int, error) {
	if e.rest == nil && !e.closed {
		n, err := e.r.Read(p)
		if !errors.Is(err, io.EOF) {
			return n, err
		}
		e.eof, e.wasWhole = true, e.whole()
		if e.end == "" || !e.wasWhole {
			e.closed = true
			return n, io.EOF
		}
		e.rest = strings.NewReader(e.end)
		if n > 0 {
			return n, nil
		}
	}
	if e.closed {
		return 0, io.EOF
	}
	n, err := e.rest.Read(p)
	if e.rest.Len() == 0 {
		e.ended, e.closed = true, true
		if n > 0 {
			return n, nil
		}
		return 0, io.EOF
	}
	return n, err
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// blanker feeds a file with the lines named in blank (counted from 1, in
// increasing order) emptied: their bytes before the line's end are left out,
// the end kept.
type blanker struct {
	r     *bufio.Reader
	blank []int64
	line  int64
	err   error
}

func (b *blanker) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	n := 0
	for n < len(p) {
		c, err := b.r.ReadByte()
		if err != nil {
			b.err = err
			break
		}
		skip := len(b.blank) > 0 && b.blank[0] == b.line
		if c == '\n' {
			b.line++
			if skip {
				b.blank = b.blank[1:]
			}
			p[n] = c
			n++
			continue
		}
		if skip {
			continue
		}
		p[n] = c
		n++
	}
	if n == 0 && b.err != nil {
		return 0, b.err
	}
	return n, nil
}

// Cancel stops a job: one that runs is stopped and leaves no file; one that
// waits for its file or its confirmation is ended and its file removed.
func (m *Manager) Cancel(id string) (Info, error) {
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return Info{}, ErrNoJob
	}
	switch j.info.State {
	case StateRunning, StateInspecting:
		cancel, done := j.cancel, j.done
		m.mu.Unlock()
		if cancel == nil {
			// An upload under way: the job ends when it is in.
			return Info{}, ErrWrongState
		}
		cancel(errCancelled)
		wait := time.NewTimer(cancelWait)
		defer wait.Stop()
		select {
		case <-done:
		case <-wait.C:
		}
		return m.Get(id)
	case StateAwaitingFile, StateReady:
		j.info.State = StateCancelled
		j.info.Confirmation = ""
		j.info.Ended = m.now()
		j.info.Expires = j.info.Ended.Add(m.limits.Keep)
		m.dropFileLocked(j)
		m.mu.Unlock()
		return m.Get(id)
	default:
		m.mu.Unlock()
		return Info{}, ErrWrongState
	}
}

// cancelWait bounds Cancel's wait for the stopped work to end: a stopped
// program's streams are waited for at most the runner's own delay.
const cancelWait = 15 * time.Second

// Delete removes a job that is not working, with its file.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[id]
	if j == nil {
		return ErrNoJob
	}
	if j.info.State == StateRunning || j.info.State == StateInspecting {
		return ErrWrongState
	}
	m.removeLocked(j)
	return nil
}

func (m *Manager) removeLocked(j *job) {
	if j.path != "" && j.readers > 0 {
		// Removed when the last download is closed (download.Close), and
		// what it holds of the disk given back then.
		j.orphan, j.orphanHeld = j.path, j.held.take()
		j.path = ""
	}
	m.dropFileLocked(j)
	delete(m.jobs, j.info.ID)
}

// Get returns what is known of a job now.
func (m *Manager) Get(id string) (Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[id]
	if j == nil {
		return Info{}, ErrNoJob
	}
	return m.infoLocked(j), nil
}

func (m *Manager) infoLocked(j *job) Info {
	info := j.info
	if info.State == StateRunning {
		info.Bytes = j.bytes.get()
	}
	info.Log, info.LogCut = j.log.Lines()
	if info.File != nil {
		f := *info.File
		info.File = &f
	}
	return info
}

// List returns the jobs, the newest first.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	out := make([]Info, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, m.infoLocked(j))
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Created.After(out[b].Created) })
	return out
}

// Download opens a finished export's file for reading. The job may be deleted,
// swept or closed while the download is open: its file is then removed when
// the download is closed (a system may refuse to remove a file that is open),
// so the caller must close it.
func (m *Manager) Download(id string) (io.ReadCloser, Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[id]
	if j == nil {
		return nil, Info{}, ErrNoJob
	}
	if j.info.Kind != KindExport || j.info.State != StateDone || j.path == "" {
		return nil, Info{}, ErrWrongState
	}
	f, err := os.Open(j.path)
	if err != nil {
		return nil, Info{}, err
	}
	j.readers++
	return &download{File: f, m: m, j: j}, m.infoLocked(j), nil
}

// download is an open download of an export's file (Download).
type download struct {
	*os.File
	m    *Manager
	j    *job
	once sync.Once
}

// Close closes the file and, when it was the job's last open download and the
// job let go of its file meanwhile, removes the file. A second Close does
// nothing more.
func (d *download) Close() error {
	err := os.ErrClosed
	d.once.Do(func() {
		err = d.File.Close()
		d.m.mu.Lock()
		defer d.m.mu.Unlock()
		d.j.readers--
		if d.j.readers == 0 && d.j.orphan != "" {
			_ = os.Remove(d.j.orphan)
			d.j.orphan = ""
			d.m.disk.give(d.j.orphanHeld)
			d.j.orphanHeld = 0
		}
	})
	return err
}

// Sweep removes the jobs whose time has passed, with their files.
func (m *Manager) Sweep() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
}

func (m *Manager) sweepLocked() {
	now := m.now()
	for _, j := range m.jobs {
		if j.info.State == StateRunning || j.info.State == StateInspecting {
			continue
		}
		if !now.Before(j.info.Expires) {
			m.removeLocked(j)
		}
	}
}

// Close ends every job of the sign-in: what works is stopped, and every file
// is removed. It waits at most wait for the work to stop.
func (m *Manager) Close(wait time.Duration) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	var dones []chan struct{}
	for _, j := range m.jobs {
		if (j.info.State == StateRunning || j.info.State == StateInspecting) && j.cancel != nil {
			j.cancel(errCancelled)
			dones = append(dones, j.done)
		}
	}
	m.mu.Unlock()
	// One limit for every job: a channel that stays closed once the time has
	// passed, so that each wait after it ends at once.
	limit := make(chan struct{})
	timer := time.AfterFunc(wait, func() { close(limit) })
	defer timer.Stop()
	for _, d := range dones {
		select {
		case <-d:
		case <-limit:
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.info.State == StateRunning || j.info.State == StateInspecting {
			// Work that has not stopped yet holds its file open (which a
			// system may refuse to remove): its own end removes it, as the
			// manager is closed (finish, inspect).
			delete(m.jobs, j.info.ID)
			continue
		}
		m.removeLocked(j)
	}
}
