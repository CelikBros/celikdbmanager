package work

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The bounds of one run. Without them a short script can make an answer of any
// size: a 1 MiB script of "select 1;" is more than 100,000 statements.
const (
	// MaxStatements is the most statements one script may hold. A longer
	// script is refused before anything runs.
	MaxStatements = 500
	// RunBudget is the most one run's answer may hold, counted as cost.go
	// counts it: the text of every statement the script was cut into, and
	// every result of every statement that ran, with its columns, rows and
	// messages. When a result does not fit, the result being read is cut
	// there and the script stops.
	RunBudget = 16 << 20
)

var (
	// ErrScriptTooLong: the script holds more than MaxStatements
	// statements. Nothing of it ran.
	ErrScriptTooLong = errors.New("the script holds more than 500 statements")
	// ErrScriptTooLarge: the texts of the script's statements alone, as
	// the answer would repeat them, pass RunBudget. Nothing of it ran.
	ErrScriptTooLarge = errors.New("the script is too large to run at once")
	// ErrResultTooLarge is the error of the statement whose results used
	// up the run's budget: its results were cut there (a result being read
	// ends as a result cut at the row limit ends; a result that did not fit
	// at all is left out), and the statements after it did not run.
	ErrResultTooLarge = errors.New("the results passed 16 MiB")
)

// Console is one console of a workspace: a place to run the person's own SQL,
// on a connection of its own (see engine.Console).
type Console struct {
	id     string
	connID string
	ec     engine.Console
	w      *Workspace
	// about is what the Source gave with the target of the open work the
	// console was opened on, and path the place it was opened in. Both are
	// fixed for the console's life: a console belongs to one open work, and
	// an edit of the connection closes that work and its consoles.
	about any
	path  engine.Path
	// fixedCost is what about and path count against a run's budget: the
	// confirmation answer repeats them (see Options.AboutCost).
	fixedCost int

	mu sync.Mutex
	// running is set while a script runs; cancel ends it and done is closed
	// when it has ended.
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
	// last is when the console was opened or last ran something.
	last time.Time
	// runs counts the scripts that ran and the runs the console took with
	// a confirmation, whatever became of them (see begin). A confirmation
	// token covers it, so a token is good for one run only.
	runs uint64
	// inTx is what the console said after its last run. It is kept so that
	// the status can be answered while a script runs, without asking the
	// engine console from a second goroutine.
	inTx   bool
	closed bool
	// closeAfterRun is set when the console was shut while a script ran:
	// the run closes the engine console once it has returned (see shut).
	closeAfterRun bool
	closeOnce     sync.Once
	// engineClosed is closed once the engine console has been closed.
	engineClosed chan struct{}
}

// ID returns the console's identifier.
func (k *Console) ID() string { return k.id }

// About returns what the Source gave with the target of the open work the
// console was opened on (see Source): what the console runs on, as it was
// opened, never looked up again.
func (k *Console) About() any { return k.about }

// OpenedPath returns the place the console was opened in, as it holds it. A
// statement run on the console may have moved it since (see Where).
func (k *Console) OpenedPath() engine.Path { return slices.Clone(k.path) }

func (k *Console) idle(now time.Time, limit time.Duration) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return !k.running && now.Sub(k.last) >= limit
}

// Status says whether a script is running and whether the person has a
// transaction open.
func (k *Console) Status() (running, inTransaction bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.running, k.inTx
}

// Stop ends the running script, if there is one: its context ends, so the
// driver stops the statement on the server and the run answers with the
// engine's "stopped" error.
func (k *Console) Stop() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.running {
		k.cancel()
	}
}

// shut stops what runs and closes the engine console, and returns a channel
// that is closed once the engine console is closed. The console has already
// been taken out of the workspace. shut never waits: the caller decides how
// long to wait for the channel (see waitClosed).
//
// The engine console is never closed while a statement runs on it, and
// nothing is asked of it once it is closed: the contract (engine.Console)
// promises nothing of a console closed under a running statement, and the run
// asks the console whether a transaction is open when it ends. So when a script
// runs, its context is ended here, which a driver honours by stopping the
// statement, and the run itself closes the engine console once it has returned
// (see end). A driver that does not stop its statement keeps its console open
// until the statement returns; nobody waits for that longer than closeWait.
// When nothing runs, the console is closed at once, in the background, so that
// a driver whose Close does not return holds up nobody.
func (k *Console) shut() <-chan struct{} {
	k.mu.Lock()
	k.closed = true
	if k.running {
		k.cancel()
		k.closeAfterRun = true
		k.mu.Unlock()
		return k.engineClosed
	}
	k.mu.Unlock()
	go k.closeEngine()
	return k.engineClosed
}

func (k *Console) closeEngine() {
	k.closeOnce.Do(func() {
		_ = k.ec.Close()
		close(k.engineClosed)
	})
}

// begin marks the console as running, or answers why it cannot run, and
// returns the console's run count as this run found it.
//
// This is where the console takes the run, and where a confirmation the run
// carries is spent (confirming): the count goes up at once, so the token, which
// signs the count, is good for this run alone, whatever becomes of it from here
// on (stopped while its place is asked, its place not the one shown, the place
// not known or not answered in time, the script refused, the engine failing).
// What is refused before this point leaves a token as it was: a request the
// server refuses (too_many_answers, a malformed body, an empty script) never
// reaches the console, and a run refused here (the console closed, or busy
// with another run) takes nothing. A run without a confirmation counts only
// when it runs (see Run), so asking for a confirmation twice gives the same
// token.
func (k *Console) begin(ctx context.Context, confirming bool) (context.Context, uint64, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil, 0, ErrUnknownConsole
	}
	if k.running {
		return nil, 0, ErrBusy
	}
	runCtx, cancel := context.WithCancel(ctx)
	k.running, k.cancel, k.done = true, cancel, make(chan struct{})
	runs := k.runs
	if confirming {
		k.runs++
	}
	return runCtx, runs, nil
}

func (k *Console) end(ran bool) {
	inTx := k.ec.InTransaction()
	k.mu.Lock()
	k.cancel()
	k.running = false
	k.inTx = inTx
	if ran {
		k.last = k.w.now()
	}
	close(k.done)
	closeNow := k.closeAfterRun
	k.mu.Unlock()
	if closeNow {
		// Shut while the script ran: the engine console is closed now
		// that nothing more will be asked of it.
		go k.closeEngine()
	}
}

// ConfirmationRequired is the answer to a script with a statement that is
// destructive, or that the driver could not class, when the request carries no
// valid confirmation for it. Token confirms exactly this script on this
// console, for its next run.
//
// What it is confirmed for is said with it: About and OpenedPath are the
// console's own (see Console.About), the target of the open work the console
// belongs to and the place it was opened in, and Where is where a statement
// run on it now would run, as the server said when it was asked; so that a
// confirmation window shows what the statements would run on, never what a
// page remembers of it. Token signs Where as well (see Console.Run).
type ConfirmationRequired struct {
	// Statements are those that ask (see asks), and with them every
	// statement before the last of those that changes the session or a
	// transaction (see changesSession), in the script's order: what they
	// do bears on where and how the statements that ask would run (a
	// statement that changes the current database, the search path, the
	// role). Each says its effect, so that the two can be told apart.
	Statements []engine.Statement
	// Indexes holds, for each of Statements, its place in the script,
	// counted from 1; Total is how many statements the script holds.
	Indexes    []int
	Total      int
	Token      string
	About      any
	OpenedPath engine.Path
	Where      Where
}

func (*ConfirmationRequired) Error() string { return "the script needs confirmation" }

// Why a confirmation's place is not known (see Where).
const (
	// PlaceNotNow: the console said it cannot answer at this moment
	// (engine.CodeNotNow).
	PlaceNotNow = "not_now"
	// PlaceError: asking failed in another way. What the error said is not
	// kept: it is not shown.
	PlaceError = "error"
)

// Where is where a statement run on a console would run now, and as whom, as
// its Place answered (see engine.Console.Place), or why that is not known.
type Where struct {
	// Known says the server answered; Place is its answer.
	Known bool
	Place engine.Place
	// Unknown says why the place is not known when Known is false:
	// PlaceNotNow or PlaceError.
	Unknown string
}

// where asks the engine console where a statement would run now.
//
// It is asked with the run's context, so that Stop, the sign-in's end and the
// request's end interrupt it, and bounded by the workspace's place timeout
// (engine.PlaceTimeout) as well as by the driver's own: the contract promises
// that bound, but the core does not rely on a driver keeping it, since the
// console is marked running and the person's script waits meanwhile. A Place
// that ignores its context too can be bounded by nothing in this process.
func (k *Console) where(ctx context.Context) Where {
	ctx, cancel := context.WithTimeout(ctx, k.w.placeTimeout)
	defer cancel()
	p, err := k.ec.Place(ctx)
	switch {
	case err == nil:
		return Where{Known: true, Place: p}
	case engine.CodeOf(err) == engine.CodeNotNow:
		return Where{Unknown: PlaceNotNow}
	default:
		return Where{Unknown: PlaceError}
	}
}

// sign writes w into a token's MAC, so that no two different places write the
// same bytes: a kind byte, then each text and each list with its length in
// front (a name may hold any character, so no separator would do).
//
// The kind byte is a second guard: the lengths alone already keep the two
// kinds apart (an unknown place writes 8 bytes and its marker, a known one at
// least 24), but the byte keeps them apart without that count being made.
func (w Where) sign(h io.Writer) {
	if !w.Known {
		_, _ = h.Write([]byte{0})
		signText(h, w.Unknown)
		return
	}
	_, _ = h.Write([]byte{1})
	signList(h, w.Place.Path)
	signList(h, w.Place.Search)
	signText(h, w.Place.User)
}

func signText(h io.Writer, s string) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(s)))
	_, _ = h.Write(n[:])
	_, _ = io.WriteString(h, s)
}

func signList(h io.Writer, list []string) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(list)))
	_, _ = h.Write(n[:])
	for _, s := range list {
		signText(h, s)
	}
}

// cost is what the place counts in a confirmation answer, beside what
// targetOverhead covers.
func (w Where) cost() int {
	if !w.Known {
		return 0
	}
	return pathCost(w.Place.Path) + pathCost(w.Place.Search) + TextCost(w.Place.User)
}

// asks reports whether a statement must be confirmed. A statement the driver
// could not class is asked about like a destructive one (see engine.Effect).
func asks(e engine.Effect) bool {
	return e != engine.EffectRead && e != engine.EffectWrite && e != engine.EffectStructure &&
		e != engine.EffectTransaction && e != engine.EffectSession
}

// changesSession reports whether a statement of this effect changes the
// session (its current database or schema, its role, a setting) or begins or
// ends a transaction. Such statements need no confirmation themselves, but a
// confirmation shows those that stand before a statement it asks about.
func changesSession(e engine.Effect) bool {
	return e == engine.EffectSession || e == engine.EffectTransaction
}

// token signs the script for this console's next run. It is an HMAC-SHA256,
// under a key that lives only as long as the process, over the connection and
// console identifiers, the console's run count, the SHA-256 of the script and
// the place the confirmation showed (see Where.sign). It is good only for
// exactly that script, on this console, for the next run the console takes
// with a confirmation, before anything else runs on it, while the console's
// place is still the one shown; that run spends it, whatever becomes of the run
// (see begin).
func (k *Console) token(script string, runs uint64, where Where) string {
	sum := sha256.Sum256([]byte(script))
	mac := hmac.New(sha256.New, k.w.tokenKey)
	mac.Write([]byte("cdm-confirm\x00"))
	mac.Write([]byte(k.connID))
	mac.Write([]byte{0})
	mac.Write([]byte(k.id))
	mac.Write([]byte{0})
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], runs)
	mac.Write(n[:])
	mac.Write(sum[:])
	where.sign(mac)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (k *Console) confirmed(script, token string, runs uint64, where Where) bool {
	if token == "" {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return false
	}
	want, _ := base64.RawURLEncoding.DecodeString(k.token(script, runs, where))
	return hmac.Equal(got, want)
}

// Set is one result of a statement.
type Set struct {
	// Columns is nil when the result carries no rows.
	Columns  []engine.Column
	Rows     [][]engine.Value
	More     bool
	Affected int64
	Messages []string
}

// StatementResult is what one statement of a script did.
type StatementResult struct {
	Statement engine.Statement
	Sets      []Set
	// Err is the engine's error, which ended the script.
	Err error
}

// RunResult is what a script did.
type RunResult struct {
	// Statements is the number of statements the script was cut into.
	// Results holds one entry for each statement that ran or was stopped
	// before it ran, in order, so Statements - len(Results) statements
	// followed and did not run.
	Statements    int
	Results       []StatementResult
	InTransaction bool
}

// Run splits the script by the console's own rules and runs its statements in
// order, each under the limits, stopping at the first error. A script of more
// than MaxStatements statements is refused with ErrScriptTooLong, and one whose
// statement texts alone pass RunBudget with ErrScriptTooLarge, before anything
// runs. The answer is bounded by RunBudget (see cost.go): the statement whose
// results use it up ends with ErrResultTooLarge.
//
// When a statement needs confirmation (see asks), the console's place is asked
// (and only then), and when confirmation is not a valid token for this script
// at this place, nothing runs and the error is a *ConfirmationRequired
// carrying the statements, the place and a token. A confirmation is spent once
// the console takes the run, whatever becomes of the run (see begin). One
// script runs at a time: a second answers ErrBusy. The run ends when ctx ends
// or Stop is called.
func (k *Console) Run(ctx context.Context, script, confirmation string, limits engine.Limits) (*RunResult, error) {
	confirming := confirmation != ""
	runCtx, runs, err := k.begin(ctx, confirming)
	if err != nil {
		return nil, err
	}
	// next is the count the console's next run will find: a confirmation
	// asked for now is signed for it.
	next := runs
	if confirming {
		next++
	}
	ran := false
	defer func() { k.end(ran) }()

	// Splitting is done while the console is marked running: how a script
	// is cut depends on the connection's settings, which a statement may be
	// changing.
	statements, err := k.ec.Split(script)
	if err != nil {
		return nil, err
	}
	if len(statements) == 0 {
		return nil, ErrEmptyScript
	}
	if len(statements) > MaxStatements {
		return nil, ErrScriptTooLong
	}
	// Every statement's text is counted at once, whether it comes to run or
	// not: the answer repeats the text of each one that runs, and the
	// confirmation answer the texts of those it asks about, which are among
	// them. So neither answer can pass the budget through its statements.
	budget := RunBudget - runOverhead - k.fixedCost
	for _, st := range statements {
		budget -= statementCost(st)
	}
	if budget < 0 {
		return nil, ErrScriptTooLarge
	}

	last := 0 // the place of the last statement that asks, counted from 1
	for i, st := range statements {
		if asks(st.Effect) {
			last = i + 1
		}
	}
	if last > 0 {
		// The place is read here, while the console is marked running
		// (begin): no other run of this console can come between reading
		// it, comparing it with what the confirmation signed, and running
		// the script. A confirmed script runs only when the place is
		// exactly the one shown, or unknown now for the same reason as
		// then; otherwise it is asked about again, with the place as it is
		// now. What can still move the place after this reading: a
		// statement of this same script before the ones that ask (the
		// confirmation lists those, see ConfirmationRequired.Statements),
		// and what other sessions do on the server meanwhile (a database or
		// schema dropped or made, a role taken away), which no reading made
		// before the script runs can see.
		where := k.where(runCtx)
		if err := runCtx.Err(); err != nil {
			// Stopped, signed out or gone while the place was asked:
			// nothing ran, and nothing is asked of the person.
			return nil, &engine.Error{Code: engine.CodeStopped, Message: "the script was stopped before it ran", Position: -1}
		}
		if !k.confirmed(script, confirmation, runs, where) {
			var shown []engine.Statement
			var indexes []int
			for i, st := range statements[:last] {
				if asks(st.Effect) || changesSession(st.Effect) {
					shown = append(shown, st)
					indexes = append(indexes, i+1)
				}
			}
			// Every statement's text was counted against the budget
			// above, so the answer, which repeats some of them, stays
			// within it; the place is counted now that it is known.
			if where.cost() > budget {
				return nil, ErrScriptTooLarge
			}
			return nil, &ConfirmationRequired{Statements: shown, Indexes: indexes, Total: len(statements),
				Token: k.token(script, next, where), About: k.about, OpenedPath: k.OpenedPath(), Where: where}
		}
	}

	if !confirming {
		// A run with a confirmation counted when the console took it
		// (begin); one without counts now that it runs.
		k.mu.Lock()
		k.runs++
		k.mu.Unlock()
	}
	ran = true

	out := &RunResult{Statements: len(statements)}
	for _, st := range statements {
		res := StatementResult{Statement: st}
		if err := runCtx.Err(); err != nil {
			// Stopped between two statements: the next one is not
			// started.
			res.Err = &engine.Error{Code: engine.CodeStopped, Message: "the script was stopped", Position: -1}
		} else {
			res.Sets, res.Err = runOne(runCtx, k.ec, st, limits, &budget)
		}
		out.Results = append(out.Results, res)
		if res.Err != nil {
			break
		}
	}
	out.InTransaction = k.ec.InTransaction()
	return out, nil
}

// runOne runs one statement under its own time limit and reads everything it
// produced, up to the row limit of each result and the run's byte budget.
//
// Each result is counted before it is taken in: first its fixed cost, its
// columns and its messages, then each row. A result whose columns and messages
// do not fit is left out; a row that does not fit cuts its result before it,
// and the result is marked as having more rows. Either way the statement is
// ended the way a result cut at the row limit is: its rows are closed and its
// outcome closed, which is where a driver stops a statement or reads the rest
// of it off the connection. The statement then ends with ErrResultTooLarge,
// unless ending it brought an engine error: that error says what happened to
// the statement, and it wins.
func runOne(ctx context.Context, ec engine.Console, st engine.Statement, limits engine.Limits, budget *int) ([]Set, error) {
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	outcome, err := ec.Run(ctx, st, limits)
	if err != nil {
		return nil, err
	}
	// tooLarge ends the statement after its budget was used up.
	tooLarge := func(sets []Set, rows engine.Rows) ([]Set, error) {
		var rowsErr error
		if rows != nil {
			rowsErr = rows.Close()
		}
		if err := outcome.Close(); err != nil {
			return sets, err
		}
		if rowsErr != nil {
			return sets, rowsErr
		}
		return sets, ErrResultTooLarge
	}
	var sets []Set
	for {
		r, err := outcome.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = outcome.Close()
			return sets, err
		}
		cost := resultOverhead
		for _, m := range r.Messages {
			cost += TextCost(m)
		}
		var cols []engine.Column
		if r.Rows != nil {
			cols = r.Rows.Columns()
			cost += ColumnsCost(cols)
		}
		if cost > *budget {
			return tooLarge(sets, r.Rows)
		}
		*budget -= cost
		set := Set{Affected: r.Affected, Messages: r.Messages, Columns: cols}
		if r.Rows != nil {
			cut := false
			for r.Rows.Next(ctx) {
				row := r.Rows.Row()
				cost := RowCost(row)
				if cost > *budget {
					cut = true
					break
				}
				*budget -= cost
				set.Rows = append(set.Rows, append([]engine.Value(nil), row...))
			}
			set.More = cut || r.Rows.More()
			if cut {
				return tooLarge(append(sets, set), r.Rows)
			}
			rowsErr := r.Rows.Err()
			closeErr := r.Rows.Close()
			if rowsErr == nil {
				rowsErr = closeErr
			}
			if rowsErr != nil {
				_ = outcome.Close()
				return append(sets, set), rowsErr
			}
		}
		sets = append(sets, set)
	}
	return sets, outcome.Close()
}
