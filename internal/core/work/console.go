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
	// runs counts the scripts that ran. A confirmation token covers it, so
	// a token is good for one run only.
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

// Path returns the place the console was opened in, as it holds it.
func (k *Console) Path() engine.Path { return slices.Clone(k.path) }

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

// begin marks the console as running, or answers why it cannot run.
func (k *Console) begin(ctx context.Context) (context.Context, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil, ErrUnknownConsole
	}
	if k.running {
		return nil, ErrBusy
	}
	runCtx, cancel := context.WithCancel(ctx)
	k.running, k.cancel, k.done = true, cancel, make(chan struct{})
	return runCtx, nil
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
// What it is confirmed for is said with it: About and Path are the console's
// own (see Console.About), the target of the open work the console belongs to
// and the place it was opened in, so that a confirmation window shows what the
// statements would run on, never what a page remembers of it.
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
	Indexes []int
	Total   int
	Token   string
	About   any
	Path    engine.Path
}

func (*ConfirmationRequired) Error() string { return "the script needs confirmation" }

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
// console identifiers, the console's run count and the SHA-256 of the script.
// It is good only for exactly that script, on this console, before anything
// else runs on it.
func (k *Console) token(script string, runs uint64) string {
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
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (k *Console) confirmed(script, token string, runs uint64) bool {
	if token == "" {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return false
	}
	want, _ := base64.RawURLEncoding.DecodeString(k.token(script, runs))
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
// When a statement needs confirmation (see asks) and confirmation is not a
// valid token for this script, nothing runs and the error is a
// *ConfirmationRequired carrying the statements and a token. One script runs at
// a time: a second answers ErrBusy. The run ends when ctx ends or Stop is
// called.
func (k *Console) Run(ctx context.Context, script, confirmation string, limits engine.Limits) (*RunResult, error) {
	runCtx, err := k.begin(ctx)
	if err != nil {
		return nil, err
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

	k.mu.Lock()
	runs := k.runs
	k.mu.Unlock()
	last := 0 // the place of the last statement that asks, counted from 1
	for i, st := range statements {
		if asks(st.Effect) {
			last = i + 1
		}
	}
	if last > 0 && !k.confirmed(script, confirmation, runs) {
		var shown []engine.Statement
		var indexes []int
		for i, st := range statements[:last] {
			if asks(st.Effect) || changesSession(st.Effect) {
				shown = append(shown, st)
				indexes = append(indexes, i+1)
			}
		}
		// Every statement's text was counted against the budget above, so
		// the answer, which repeats some of them, stays within it.
		return nil, &ConfirmationRequired{Statements: shown, Indexes: indexes, Total: len(statements),
			Token: k.token(script, runs), About: k.about, Path: k.Path()}
	}

	k.mu.Lock()
	k.runs++
	k.mu.Unlock()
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
