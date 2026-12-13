package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file holds the routes of exports and imports. The work itself is the
// core's (transfer.Manager); a sign-in's jobs are reached only through its own
// manager, found by the sign-in's workspace, and each job by an identifier of
// 32 random hex digits: a job of another sign-in is not found.

// TransferOptions configure exports and imports.
type TransferOptions struct {
	// Dir is where the files of the jobs live: the program's data directory.
	Dir string
	// Runner runs the client programs; with none, the program offers neither
	// exports nor imports (not_supported).
	Runner transfer.Runner
	// Limits are the jobs' limits; transfer.DefaultLimits when zero.
	Limits transfer.Limits
	// UploadTotal overrides uploadTotal, and WriteTotal transferWriteTotal
	// (tests).
	UploadTotal time.Duration
	WriteTotal  time.Duration
}

// transferOptions are the options the server runs its transfers with: o's in
// the stand-alone way, none in the panel's way (o.Panel), whatever o says. The
// panel's way does not carry exports and imports: its bounds (the memory, the
// budget of one or two connections a sign-in holds, no file written but under
// its own folder) were measured without them, and a client program would sign
// in beside the budget. With no runner the transfer routes answer
// not_supported before anything of a request is read, no connection's
// features offer them, no job and no folder is made, and no client program is
// started (offered, offeredSet, jobsOf).
func transferOptions(o Options) TransferOptions {
	if o.Panel != nil {
		return TransferOptions{}
	}
	return o.Transfer
}

// The limits of the transfer routes.
const (
	// uploadType is the body type of a file sent for import.
	uploadType = "application/octet-stream"
	// uploadTotal bounds the time a file sent for import takes to arrive,
	// beside the time each read gets (bodyTimeout): 1 GiB in 30 minutes is
	// 0.6 MB a second, which a browser on this computer passes by far.
	uploadTotal = 30 * time.Minute
	// transferWriteTotal bounds the time a download takes to be written,
	// beside the time each write gets (writeWait).
	transferWriteTotal = time.Hour
	// closeJobsWait bounds the wait for the jobs of a sign-in that ended to
	// stop (their programs are stopped at once; see transfer.Manager.Close).
	closeJobsWait = 15 * time.Second
)

// The codes of the transfer routes.
const (
	// codeNotSupported: the connection, or this program, does not offer the
	// work (status 422).
	codeNotSupported = string(engine.CodeNotSupported)
	// codeWrongState: the job is not in a state that allows the request
	// (status 409).
	codeWrongState = "wrong_state"
	// codeTooManyJobs: the sign-in keeps as many jobs as it may; delete one
	// (status 409).
	codeTooManyJobs = "too_many_jobs"
	// codeTooManyWorking: as many jobs as may are working at once (status
	// 409).
	codeTooManyWorking = "too_many_working"
	// codeWrongConfirmation: the confirmation is not the job's present one
	// (status 409); the job holds the present one.
	codeWrongConfirmation = "wrong_confirmation"
	// codePlanChanged: the plan of an import changed since it was shown
	// (status 409); the job holds the new plan and a new confirmation.
	codePlanChanged = "plan_changed"
	// codeTooLarge: a file passed the program's bound (status 413, with
	// limit in bytes).
	codeTooLarge = transfer.CodeTooLarge
)

// transferJobs holds the job managers of the sign-ins, by their workspaces.
type transferJobs struct {
	options TransferOptions

	mu     sync.Mutex
	closed bool
	jobs   map[*work.Workspace]*transfer.Manager
	// disk bounds the files of every sign-in's jobs together
	// (transfer.Limits.MaxDisk).
	disk *transfer.Disk
}

func (s *Server) limits() transfer.Limits {
	if s.transfer.options.Limits == (transfer.Limits{}) {
		return transfer.DefaultLimits
	}
	return s.transfer.options.Limits
}

func (s *Server) transferWriteTotal() time.Duration {
	if d := s.transfer.options.WriteTotal; d > 0 {
		return d
	}
	return transferWriteTotal
}

func (s *Server) uploadTotal() time.Duration {
	if d := s.transfer.options.UploadTotal; d > 0 {
		return d
	}
	return uploadTotal
}

// uploadRoute reports whether a request is for a route that takes a file.
func (s *Server) uploadRoute(r *http.Request) bool {
	_, pattern := s.mux.Handler(r)
	return s.routeOf[pattern].upload
}

// handleUpload registers a route that needs a sign-in and takes a file as its
// body, of type application/octet-stream: the body is not read before the
// handler (no maxBody), which streams it into a file within the program's
// bound, giving each read the time for reading a body.
func (s *Server) handleUpload(pattern string, h func(*call)) {
	s.handle(pattern, signedIn, h)
	rt := s.routeOf[pattern]
	rt.upload = true
	s.routeOf[pattern] = rt
}

// handleStream registers a route that needs a sign-in and writes a file as its
// answer, from the disk, in pieces: it holds no more than a piece in memory, so
// it does not count against maxAnswers, and its writing may take up to
// transferWriteTotal, each piece within writeWait.
func (s *Server) handleStream(pattern string, h func(*call)) {
	s.handle(pattern, signedIn, h)
	rt := s.routeOf[pattern]
	rt.stream = true
	s.routeOf[pattern] = rt
}

// transferRoutes registers the routes of exports and imports. Each needs a
// sign-in; every body and answer is JSON unless said otherwise, and every
// answer that is a job is jobJSON.
//
//	GET    /transfers/forms               200 transferFormsJSON
//	POST   /connections/{id}/exports      exportBody → 202 the job, state "running"
//	POST   /connections/{id}/imports      importBody → 201 the job, state "awaiting_file"
//	GET    /transfers                     200 jobsJSON, the sign-in's jobs
//	GET    /transfers/{jid}               200 the job
//	PUT    /transfers/{jid}/file          the file, application/octet-stream → 202 the job, state "inspecting"
//	GET    /transfers/{jid}/file          200 the file, application/octet-stream, with Content-Disposition
//	                                      (attachment, the job's file name), Content-Length and Repr-Digest
//	                                      (sha-256, RFC 9530)
//	POST   /transfers/{jid}/run           confirmJobBody → 202 the job, state "running"
//	POST   /transfers/{jid}/cancel        {} → 200 the job, state "cancelled"
//	DELETE /transfers/{jid}               204, no body
//
// A job's life: an export is "running", then "done" (its file can be fetched),
// "failed" or "cancelled". An import is "awaiting_file"; with its file it is
// "inspecting"; then "ready" (a plan and a confirmation wait for the person),
// "refused" (the file, or the user it would run as, was refused; nothing ran;
// the job's error says why) or "failed"; a run makes a ready import "running",
// then "done", "failed" or "cancelled". A job is kept until it is deleted, its
// time passes (expires) or the sign-in ends.
//
// The errors, each {"error": {...}} as everywhere (apiError, with
// transferErrorJSON's members for a client program):
//
//   - 422 not_supported: this program offers no exports and imports (no
//     runner, or the panel's way), or the connection does not; nothing of
//     the request was read;
//   - 404 not_found: no such connection, or no such job of this sign-in;
//   - 409 wrong_state, too_many_jobs, too_many_working, wrong_confirmation,
//     plan_changed (see the codes above);
//   - 413 too_large, with limit: a file past the program's bound; 507
//     too_large: the disk the jobs' files live on is full;
//   - 400 invalid_request: a body the route does not take (with field), or
//     an empty file; 408 request_timeout: a file that did not arrive in time;
//   - 422 client_missing or client_old, with program, found, least and fix:
//     the engine's client program is not there or is older than the work
//     needs; 422 client_blocked, with program and no fix: the program is
//     there, but the system did not let the tool start it (under the
//     release's own service unit nothing but the tool may be started);
//   - an engine's refusal of an export, which the driver is asked for before
//     the job is made, as every route answers one (engineFail; a database
//     outside the sign-in's list is 403 database_not_listed). An import asks
//     the driver only once its file is in: a refusal then (the file, the
//     database, or a user whose rights reach beyond it, privileged_user) is
//     the job's error (failureJSON) with the state "refused" or "failed".
func (s *Server) transferRoutes(v1 string) {
	// What the drivers ask beside the common choices, and the limits; it
	// says whether this program offers the work at all.
	s.handle("GET "+v1+"/transfers/forms", signedIn, s.transferForms)
	// Starting a job on a saved connection: an export runs at once; an
	// import waits for its file.
	s.handle("POST "+v1+"/connections/{id}/exports", signedIn, s.offered(s.startExport))
	s.handle("POST "+v1+"/connections/{id}/imports", signedIn, s.offered(s.startImport))
	// The jobs of the sign-in. One job's answer is a few hundred KiB at
	// most (its log, its inspection and its plan are bounded); the list of
	// MaxJobs of them passes largeAnswer, so it counts against maxAnswers.
	s.handleLarge("GET "+v1+"/transfers", s.offered(s.listJobs))
	s.handle("GET "+v1+"/transfers/{jid}", signedIn, s.offered(s.getJob))
	s.handleUpload("PUT "+v1+"/transfers/{jid}/file", s.offered(s.uploadFile))
	s.handleStream("GET "+v1+"/transfers/{jid}/file", s.offered(s.downloadFile))
	s.handle("POST "+v1+"/transfers/{jid}/run", signedIn, s.offered(s.runImport))
	s.handle("POST "+v1+"/transfers/{jid}/cancel", signedIn, s.offered(s.cancelJob))
	s.handle("DELETE "+v1+"/transfers/{jid}", signedIn, s.offered(s.deleteJob))
}

// offered answers not_supported, before anything of the request is read, when
// the program was given no runner: it then offers neither exports nor imports
// (the forms say so, and a connection's features say so; see offeredSet).
func (s *Server) offered(h func(*call)) func(*call) {
	return func(c *call) {
		if s.transfer.options.Runner == nil {
			if c.r.Method == http.MethodPut {
				// The file sent is not read (see uploadFile).
				c.w.Header().Set("Connection", "close")
			}
			transferFail(c.w, errNoRunner)
			return
		}
		h(c)
	}
}

// offeredSet is a session's answers as the program offers them: without a
// runner, export and import are not supported whatever the driver answers.
func (s *Server) offeredSet(set engine.Set) engine.Set {
	if s.transfer.options.Runner != nil {
		return set
	}
	answers := make(map[engine.Feature]engine.Answer)
	for _, id := range set.Features() {
		answers[id], _ = set.Answer(id)
	}
	for _, id := range []engine.Feature{engine.TransferExport, engine.TransferImport} {
		if _, ok := answers[id]; ok {
			answers[id] = engine.Answer{Support: engine.NotSupported, Note: "This program runs no client programs here."}
		}
	}
	return engine.NewSet(answers)
}

// errNoRunner refuses the work when the program has no way to run the client
// programs.
var errNoRunner = errors.New("this program was started without a way to run the engines' client programs")

// jobsOf returns the job manager of a request's sign-in, made on first use.
func (s *Server) jobsOf(c *call) (*transfer.Manager, bool) {
	t := &s.transfer
	if t.options.Runner == nil {
		transferFail(c.w, errNoRunner)
		return nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		fail(c.w, work.ErrEnded)
		return nil, false
	}
	if t.jobs == nil {
		t.jobs = make(map[*work.Workspace]*transfer.Manager)
	}
	m := t.jobs[c.ws]
	if m == nil {
		if t.disk == nil {
			t.disk = transfer.NewDisk(s.limits().MaxDisk)
		}
		m = transfer.NewManager(t.options.Dir, t.options.Runner, s.limits(), s.now).UseDisk(t.disk)
		t.jobs[c.ws] = m
	}
	return m, true
}

// sweepTransfers ends the jobs of every sign-in whose workspace is not among
// the live ones (their programs were stopped when it ended; here their files
// are removed) and removes the live sign-ins' jobs whose time has passed.
func (s *Server) sweepTransfers(live []*work.Workspace) {
	alive := make(map[*work.Workspace]bool, len(live))
	for _, ws := range live {
		alive[ws] = true
	}
	t := &s.transfer
	t.mu.Lock()
	var ended, kept []*transfer.Manager
	for ws, m := range t.jobs {
		if alive[ws] {
			kept = append(kept, m)
			continue
		}
		delete(t.jobs, ws)
		ended = append(ended, m)
	}
	t.mu.Unlock()
	for _, m := range ended {
		go m.Close(closeJobsWait)
	}
	for _, m := range kept {
		m.Sweep()
	}
}

// closeTransfers ends every job and removes every file, at the program's stop.
func (s *Server) closeTransfers() {
	t := &s.transfer
	t.mu.Lock()
	t.closed = true
	jobs := t.jobs
	t.jobs = nil
	t.mu.Unlock()
	var wg sync.WaitGroup
	for _, m := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.Close(closeJobsWait)
		}()
	}
	wg.Wait()
}

// opener gives a job its calls on the connection (see transfer.Opener).
func opener(ws *work.Workspace, conn string) transfer.Opener {
	return transfer.Opener{
		Start: func(ctx context.Context) (*work.Call, error) { return ws.Call(ctx, conn) },
		Work:  func(ctx context.Context) (*work.Call, error) { return ws.CallOpen(ctx, conn) },
	}
}

var jobID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// job returns the manager and the job identifier of a request, or answers
// not_found for an identifier that cannot be a job's.
func (s *Server) job(c *call) (*transfer.Manager, string, bool) {
	id := c.r.PathValue("jid")
	if !jobID.MatchString(id) {
		transferFail(c.w, transfer.ErrNoJob)
		return nil, "", false
	}
	m, ok := s.jobsOf(c)
	return m, id, ok
}

// --- wire -----------------------------------------------------------------

// transferErrorJSON is an error answer of a transfer route: the common error,
// and for a client program that is missing or older than the work needs,
// which program, the version it said and the least the work needs, and a text
// key of the connection's driver that says how to get a fitting one; for one
// the system did not let the tool start (client_blocked), the program alone.
type transferErrorJSON struct {
	apiError
	Fix     string `json:"fix,omitempty"`
	Program string `json:"program,omitempty"`
	Found   string `json:"found,omitempty"`
	Least   string `json:"least,omitempty"`
}

type transferErrorBody struct {
	Error transferErrorJSON `json:"error"`
}

// failureJSON is why a job failed or was refused (see transfer.Failure). Code
// is the tool's (client_missing, client_blocked, client_old, client_failed, too_large,
// time_limit, file_changed, not_open, sign_in_required, refused,
// internal_error, not_supported) or an engine's code (privileged_user,
// database_not_listed, and the others every route may answer); Message says it
// in words; State is the engine's own error code where the failure is an
// engine's, "" otherwise. Program, Found, Least and Fix mean what they mean in
// transferErrorJSON: the client program, and for client_old the version it
// said ("" when its answer named none) and the least the work needs, both
// dotted numbers; Fix is a text key of the connection's driver that says how
// to get a fitting program, "" when none is known. Details are the driver's
// stable words with an engine's code, as every route answers them
// (apiError.Details): for privileged_user each way the user's rights reach
// beyond the database; [] when there are none.
type failureJSON struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	State   string   `json:"state"`
	Fix     string   `json:"fix"`
	Program string   `json:"program"`
	Found   string   `json:"found"`
	Least   string   `json:"least"`
	Details []string `json:"details"`
}

type progressJSON struct {
	// Bytes is what was written (an export) or fed to the program (an
	// import, counted in the file as it was sent) so far; Total is the
	// import file's size, 0 for an export.
	Bytes int64 `json:"bytes"`
	Total int64 `json:"total"`
}

type fileJSON struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	Compressed bool   `json:"compressed"`
}

type kindJSON struct {
	Words string `json:"words"`
	Count int64  `json:"count"`
}

type refusalJSON struct {
	Line    int64  `json:"line"`
	Rule    string `json:"rule"`
	Reason  string `json:"reason"`
	Excerpt string `json:"excerpt"`
}

// inspectionJSON is what the driver read in an import file (see
// engine.Inspection); Reason is a text key of the connection's driver. Code is
// how many statements define code that can run while the file loads or later
// (functions, procedures, triggers, rules, events, blocks), which runs with
// the user's rights and is not judged beyond what the driver reads with
// certainty.
type inspectionJSON struct {
	Statements  int64         `json:"statements"`
	Kinds       []kindJSON    `json:"kinds"`
	KindsCut    bool          `json:"kinds_cut"`
	Rows        int64         `json:"rows"`
	Destructive int64         `json:"destructive"`
	Code        int64         `json:"code"`
	Refusals    []refusalJSON `json:"refusals"`
	RefusalsCut bool          `json:"refusals_cut"`
	Blank       []int64       `json:"blank"`
}

// importPlanJSON is what an import will run, as the confirmation window shows it: the
// program, its arguments and its environment as they are given to it (a file
// it is handed, a password file, written "<file>"), the database, the user,
// and whether a failure leaves the database as it was; Note is a text key of
// the connection's driver that says what a failure leaves. Code is, when the
// inspection counted code the file defines (inspectionJSON.Code), a text key
// of the connection's driver that says this code runs with the user's rights
// and can do whatever the database user, and every role it may take, may do;
// "" otherwise. Unknown is then true: the window asks for the run as it does
// for a change the tool cannot class.
type importPlanJSON struct {
	Program  string   `json:"program"`
	Args     []string `json:"args"`
	Env      []string `json:"env"`
	Database []string `json:"database"`
	User     string   `json:"user"`
	Atomic   bool     `json:"atomic"`
	Note     string   `json:"note"`
	Code     string   `json:"code"`
	Unknown  bool     `json:"unknown"`
}

// jobJSON is one job. Kind is "export" or "import". State is one of
// "awaiting_file" (an import waits for its file), "inspecting" (the driver
// reads the file), "ready" (inspected, nothing refused it; it waits for the
// person's confirmation), "refused" (the file or the user was refused; nothing
// ran), "running" (the client program runs), "done", "failed" (Error says
// why) and "cancelled" (the person stopped it); transferRoutes gives the
// order. Path is the database. Times are RFC 3339 in UTC, "" when not reached.
// Confirmation is set only while an import is ready: a run sends it back.
type jobJSON struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	Connection   string            `json:"connection"`
	Path         []string          `json:"path"`
	State        string            `json:"state"`
	Created      string            `json:"created"`
	Started      string            `json:"started"`
	Ended        string            `json:"ended"`
	Expires      string            `json:"expires"`
	Progress     progressJSON      `json:"progress"`
	Tables       []refJSON         `json:"tables"`
	Content      string            `json:"content"`
	Compress     bool              `json:"compress"`
	Options      map[string]string `json:"options"`
	File         *fileJSON         `json:"file"`
	Log          []string          `json:"log"`
	LogCut       int64             `json:"log_cut"`
	Error        *failureJSON      `json:"error"`
	Inspection   *inspectionJSON   `json:"inspection"`
	Plan         *importPlanJSON   `json:"plan"`
	Confirmation string            `json:"confirmation"`
}

var contents = map[engine.Content]string{
	engine.ContentBoth:      "both",
	engine.ContentStructure: "structure",
	engine.ContentData:      "data",
}

func timeJSON(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func toJobJSON(in transfer.Info) jobJSON {
	out := jobJSON{
		ID: in.ID, Kind: string(in.Kind), Connection: in.Connection, Path: nonNil(in.Database), State: string(in.State),
		Created: timeJSON(in.Created), Started: timeJSON(in.Started), Ended: timeJSON(in.Ended), Expires: timeJSON(in.Expires),
		Progress: progressJSON{Bytes: in.Bytes, Total: in.Total},
		Tables:   []refJSON{}, Content: contents[in.Content], Compress: in.Compress, Options: in.Options,
		Log: nonNil(in.Log), LogCut: in.LogCut, Confirmation: in.Confirmation,
	}
	if out.Options == nil {
		out.Options = map[string]string{}
	}
	for _, t := range in.Tables {
		out.Tables = append(out.Tables, *toRefJSON(t))
	}
	if f := in.File; f != nil {
		out.File = &fileJSON{Name: f.Name, Size: f.Size, SHA256: f.SHA256, Compressed: f.Compressed}
	}
	if f := in.Failure; f != nil {
		out.Error = &failureJSON{Code: f.Code, Message: f.Message, State: f.State, Fix: string(f.Fix), Program: f.Program,
			Found: f.Found, Least: f.Least, Details: nonNil(stableWords(f.Details))}
	}
	if i := in.Inspection; i != nil {
		ij := &inspectionJSON{Statements: i.Statements, Kinds: []kindJSON{}, KindsCut: i.KindsCut, Rows: i.Rows,
			Destructive: i.Destructive, Code: i.Code, Refusals: []refusalJSON{}, RefusalsCut: i.RefusalsCut, Blank: append([]int64{}, i.Blank...)}
		for _, k := range i.Kinds {
			ij.Kinds = append(ij.Kinds, kindJSON{Words: k.Words, Count: k.Count})
		}
		for _, r := range i.Refusals {
			ij.Refusals = append(ij.Refusals, refusalJSON{Line: r.Line, Rule: r.Rule, Reason: string(r.Reason), Excerpt: r.Excerpt})
		}
		out.Inspection = ij
	}
	if p := in.Plan; p != nil {
		out.Plan = &importPlanJSON{Program: p.Program, Args: nonNil(p.Args), Env: nonNil(p.Env), Database: nonNil(p.Database),
			User: p.User, Atomic: p.Atomic, Note: p.Note, Code: p.Code, Unknown: p.Unknown}
	}
	return out
}

// transferFail answers an error of a transfer route.
func transferFail(w http.ResponseWriter, err error) {
	var de *transfer.DriverError
	if f, ok := transfer.ClientFailure(err); ok {
		writeJSON(w, http.StatusUnprocessableEntity, transferErrorBody{transferErrorJSON{
			apiError: coreError(f.Code, f.Message), Fix: string(f.Fix), Program: f.Program, Found: f.Found, Least: f.Least}})
		return
	}
	switch {
	case errors.As(err, &de):
		engineFail(w, de.Err)
	case errors.Is(err, errNoRunner):
		writeError(w, http.StatusUnprocessableEntity, coreError(codeNotSupported, errNoRunner.Error()))
	case errors.Is(err, transfer.ErrNoJob):
		writeError(w, http.StatusNotFound, coreError(codeNotFound,
			"there is no such job; a job is removed a while after it ended, and when the sign-in ends"))
	case errors.Is(err, transfer.ErrWrongState):
		writeError(w, http.StatusConflict, coreError(codeWrongState, "the job is not in a state that allows this; load it again"))
	case errors.Is(err, transfer.ErrTooManyJobs):
		writeError(w, http.StatusConflict, coreError(codeTooManyJobs, "as many jobs as the program keeps are kept already; delete one first"))
	case errors.Is(err, transfer.ErrTooManyWorking):
		writeError(w, http.StatusConflict, coreError(codeTooManyWorking,
			"as many jobs as may are working at once already; wait for one of them, or stop it"))
	case errors.Is(err, transfer.ErrWrongConfirmation):
		writeError(w, http.StatusConflict, coreError(codeWrongConfirmation,
			"the confirmation is not this job's present one; load the job and confirm what it shows"))
	case errors.Is(err, transfer.ErrPlanChanged):
		writeError(w, http.StatusConflict, coreError(codePlanChanged,
			"what the import would run changed since it was shown; nothing ran; load the job and confirm what it shows now"))
	case errors.Is(err, transfer.ErrEmpty):
		writeError(w, http.StatusBadRequest, coreError(codeInvalidRequest, "the file is empty"))
	case errors.Is(err, transfer.ErrDiskFull):
		writeError(w, http.StatusInsufficientStorage, coreError(codeTooLarge, transfer.ErrDiskFull.Error()))
	case errors.Is(err, transfer.ErrClosed):
		fail(w, work.ErrEnded)
	case errors.Is(err, transfer.ErrNotSupported):
		writeError(w, http.StatusUnprocessableEntity, coreError(codeNotSupported, "this connection does not offer this"))
	default:
		fail(w, err)
	}
}

// tooLarge answers a file past the program's bound.
func tooLarge(w http.ResponseWriter, limit int64) {
	e := coreError(codeTooLarge, "the file is larger than "+sizeText(limit)+", the most this program takes")
	e.Limit = int(min(limit, int64(^uint(0)>>1)))
	writeError(w, http.StatusRequestEntityTooLarge, e)
}

// --- forms ----------------------------------------------------------------

type limitsJSON struct {
	MaxFile       int64 `json:"max_file_bytes"`
	MaxExpanded   int64 `json:"max_expanded_bytes"`
	ExportSeconds int64 `json:"export_seconds"`
	InspectSecond int64 `json:"inspect_seconds"`
	ImportSeconds int64 `json:"import_seconds"`
	KeepSeconds   int64 `json:"keep_seconds"`
	MaxJobs       int   `json:"max_jobs"`
	MaxWorking    int   `json:"max_working"`
	// MaxDisk bounds the files of every sign-in's jobs together.
	MaxDisk int64 `json:"max_disk_bytes"`
}

type driverFormsJSON struct {
	Driver string      `json:"driver"`
	Export []fieldJSON `json:"export"`
	Import []fieldJSON `json:"import"`
}

type transferFormsJSON struct {
	// Offered is false when the program has no way to run the client
	// programs: no connection offers exports or imports then.
	Offered bool              `json:"offered"`
	Limits  limitsJSON        `json:"limits"`
	Drivers []driverFormsJSON `json:"drivers"`
}

func (s *Server) transferForms(c *call) {
	l := s.limits()
	out := transferFormsJSON{
		Offered: s.transfer.options.Runner != nil,
		Limits: limitsJSON{MaxFile: l.MaxFile, MaxExpanded: l.MaxExpanded, ExportSeconds: int64(l.ExportTime / time.Second),
			InspectSecond: int64(l.InspectTime / time.Second), ImportSeconds: int64(l.ImportTime / time.Second),
			KeepSeconds: int64(l.Keep / time.Second), MaxJobs: l.MaxJobs, MaxWorking: l.MaxWorking, MaxDisk: l.MaxDisk},
		Drivers: []driverFormsJSON{},
	}
	for _, d := range s.reg.Drivers() {
		export, imp := transfer.Forms(d)
		out.Drivers = append(out.Drivers, driverFormsJSON{Driver: d.Info().ID, Export: fieldsJSON(export), Import: fieldsJSON(imp)})
	}
	writeJSON(c.w, http.StatusOK, out)
}

// --- starting -------------------------------------------------------------

// exportBody asks for an export of the database Path: of the tables named, or
// of all of it when none is; Content is "both" (the default), "structure" or
// "data"; Compress asks for the file compressed (gzip); Options are the values
// of the driver's export form.
type exportBody struct {
	Path     []string          `json:"path"`
	Tables   []refJSON         `json:"tables"`
	Content  string            `json:"content"`
	Compress bool              `json:"compress"`
	Options  map[string]string `json:"options"`
}

// importBody asks for an import into the database Path; Options are the values
// of the driver's import form.
type importBody struct {
	Path    []string          `json:"path"`
	Options map[string]string `json:"options"`
}

func contentOf(s string) (engine.Content, error) {
	switch s {
	case "", "both":
		return engine.ContentBoth, nil
	case "structure":
		return engine.ContentStructure, nil
	case "data":
		return engine.ContentData, nil
	}
	return 0, &work.FieldError{Field: "content", Message: "the field \"content\" must be both, structure or data"}
}

// connectionExists answers not_found for a connection that is not saved.
func connectionExists(c *call) (string, bool) {
	id := c.r.PathValue("id")
	if _, err := c.sess.connection(id); err != nil {
		fail(c.w, err)
		return "", false
	}
	return id, true
}

func (s *Server) startExport(c *call) {
	var body exportBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	content, err := contentOf(body.Content)
	if err != nil {
		fail(c.w, err)
		return
	}
	if len(body.Tables) > transfer.MaxTables {
		fail(c.w, &work.FieldError{Field: "tables", Message: "an export names at most " + strconv.Itoa(transfer.MaxTables) + " tables"})
		return
	}
	m, ok := s.jobsOf(c)
	if !ok {
		return
	}
	conn, ok := connectionExists(c)
	if !ok {
		return
	}
	req := engine.ExportRequest{Database: engine.Path(body.Path), Content: content, Options: body.Options}
	for _, t := range body.Tables {
		req.Tables = append(req.Tables, t.ref())
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), engineTimeout)
	defer cancel()
	info, err := m.Export(ctx, conn, opener(c.ws, conn), req, body.Compress)
	if err != nil {
		transferFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusAccepted, toJobJSON(info))
}

func (s *Server) startImport(c *call) {
	var body importBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	m, ok := s.jobsOf(c)
	if !ok {
		return
	}
	conn, ok := connectionExists(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), engineTimeout)
	defer cancel()
	info, err := m.NewImport(ctx, conn, opener(c.ws, conn), engine.ImportRequest{Database: engine.Path(body.Path), Options: body.Options})
	if err != nil {
		transferFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusCreated, toJobJSON(info))
}

// --- jobs -----------------------------------------------------------------

type jobsJSON struct {
	Jobs []jobJSON `json:"jobs"`
}

func (s *Server) listJobs(c *call) {
	m, ok := s.jobsOf(c)
	if !ok {
		return
	}
	out := jobsJSON{Jobs: []jobJSON{}}
	for _, info := range m.List() {
		out.Jobs = append(out.Jobs, toJobJSON(info))
	}
	writeJSON(c.w, http.StatusOK, out)
}

func (s *Server) getJob(c *call) {
	m, id, ok := s.job(c)
	if !ok {
		return
	}
	info, err := m.Get(id)
	if err != nil {
		transferFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusOK, toJobJSON(info))
}

// uploadReader gives each read of a file sent for import its own time (wait),
// never past end, and notes a read that ran out of time.
type uploadReader struct {
	r        io.Reader
	rc       *http.ResponseController
	wait     time.Duration
	end      time.Time
	timedOut bool
}

func (u *uploadReader) Read(p []byte) (int, error) {
	d := time.Now().Add(u.wait)
	if u.end.Before(d) {
		d = u.end
	}
	_ = u.rc.SetReadDeadline(d)
	n, err := u.r.Read(p)
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		u.timedOut = true
	}
	return n, err
}

func (s *Server) uploadFile(c *call) {
	m, id, ok := s.job(c)
	if !ok {
		return
	}
	rc := http.NewResponseController(c.w)
	// What is not read of a refused body is left unread (see dropBody).
	refuse := func() {
		c.w.Header().Set("Connection", "close")
		_ = rc.SetReadDeadline(time.Now())
	}
	limit := m.Limits().MaxFile
	if c.r.ContentLength > limit {
		refuse()
		tooLarge(c.w, limit)
		return
	}
	job, err := m.Get(id)
	if err != nil {
		refuse()
		transferFail(c.w, err)
		return
	}
	body := &uploadReader{r: c.r.Body, rc: rc, wait: s.bodyTimeout, end: time.Now().Add(s.uploadTotal())}
	info, err := m.Upload(id, body, opener(c.ws, job.Connection))
	switch {
	case err == nil:
		_ = rc.SetReadDeadline(time.Time{})
		writeJSON(c.w, http.StatusAccepted, toJobJSON(info))
	case body.timedOut:
		refuse()
		writeError(c.w, http.StatusRequestTimeout, coreError(codeRequestTimeout, "the file did not arrive in time"))
	case errors.Is(err, transfer.ErrTooLarge):
		refuse()
		tooLarge(c.w, limit)
	default:
		refuse()
		transferFail(c.w, err)
	}
}

func (s *Server) downloadFile(c *call) {
	m, id, ok := s.job(c)
	if !ok {
		return
	}
	f, info, err := m.Download(id)
	if err != nil {
		transferFail(c.w, err)
		return
	}
	defer f.Close()
	h := c.w.Header()
	h.Set("Content-Type", "application/octet-stream")
	// The name is of the tool's own making (see transfer.FileInfo): letters,
	// digits, "-" and ".", nothing to escape.
	h.Set("Content-Disposition", `attachment; filename="`+info.File.Name+`"`)
	h.Set("Content-Length", strconv.FormatInt(info.File.Size, 10))
	if sum, err := hex.DecodeString(info.File.SHA256); err == nil {
		// RFC 9530, section 3.
		h.Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(sum)+":")
	}
	c.w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(struct{ io.Writer }{c.w}, f)
}

// confirmJobBody confirms a ready import: Confirmation is the job's present one.
type confirmJobBody struct {
	Confirmation string `json:"confirmation"`
}

func (s *Server) runImport(c *call) {
	var body confirmJobBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	m, id, ok := s.job(c)
	if !ok {
		return
	}
	info, err := m.Get(id)
	if err != nil {
		transferFail(c.w, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), engineTimeout)
	defer cancel()
	info, err = m.Run(ctx, id, body.Confirmation, opener(c.ws, info.Connection))
	if err != nil {
		transferFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusAccepted, toJobJSON(info))
}

func (s *Server) cancelJob(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	m, id, ok := s.job(c)
	if !ok {
		return
	}
	info, err := m.Cancel(id)
	if err != nil {
		transferFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusOK, toJobJSON(info))
}

func (s *Server) deleteJob(c *call) {
	m, id, ok := s.job(c)
	if !ok {
		return
	}
	if err := m.Delete(id); err != nil {
		transferFail(c.w, err)
		return
	}
	noContent(c.w)
}
