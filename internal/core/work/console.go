package work

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The bounds of one run. Without them a short script can make an answer of any
// size: a 1 MiB script of "select 1;" is more than 100,000 statements.
const (
	// MaxStatements is the most statements one script may hold. A longer
	// script is refused before anything runs.
	MaxStatements = 500
	// RunBudget is the most cell data one run returns, counted by CellCost
	// over every row of every result. When it is used up the result being
	// read is cut there and the script stops.
	RunBudget = 16 << 20
)

var (
	// ErrScriptTooLong: the script holds more than MaxStatements
	// statements. Nothing of it ran.
	ErrScriptTooLong = errors.New("the script holds more than 500 statements")
	// ErrResultTooLarge is the error of the statement whose result used up
	// the run's budget: its result was cut there, it ended as a result cut
	// at the row limit ends, and the statements after it did not run.
	ErrResultTooLarge = errors.New("the results passed 16 MiB")
)

// cellOverhead is what every cell counts besides its text: the share of the
// answer that carries its flags and size.
const cellOverhead = 96

// CellCost is what one value counts against a byte budget: the length of its
// text as JSON writes it (every character escaped as the API escapes it), and
// cellOverhead.
func CellCost(v engine.Value) int {
	n := cellOverhead
	s := v.Text
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			switch {
			case b == '"' || b == '\\' || b == '\n' || b == '\r' || b == '\t':
				n += 2
			case b < 0x20 || b == '<' || b == '>' || b == '&':
				n += 6
			default:
				n++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || r == '\u2028' || r == '\u2029' {
			n += 6
		} else {
			n += size
		}
		i += size
	}
	return n
}

// RowCost is the sum of CellCost over a row.
func RowCost(row []engine.Value) int {
	n := 0
	for _, v := range row {
		n += CellCost(v)
	}
	return n
}

// Console is one console of a workspace: a place to run the person's own SQL,
// on a connection of its own (see engine.Console).
type Console struct {
	id     string
	connID string
	ec     engine.Console
	w      *Workspace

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
	inTx      bool
	closed    bool
	closeOnce sync.Once
}

// ID returns the console's identifier.
func (k *Console) ID() string { return k.id }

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

// shut stops what runs, waits for it to end and closes the engine console. The
// console has already been taken out of the workspace.
func (k *Console) shut() {
	k.mu.Lock()
	k.closed = true
	running, done := k.running, k.done
	if running {
		k.cancel()
	}
	k.mu.Unlock()
	if running {
		select {
		case <-done:
		case <-time.After(closeWait):
		}
	}
	k.closeEngine()
}

func (k *Console) closeEngine() {
	k.closeOnce.Do(func() { _ = k.ec.Close() })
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
	k.mu.Unlock()
}

// ConfirmationRequired is the answer to a script with a statement that is
// destructive, or that the driver could not class, when the request carries no
// valid confirmation for it. Token confirms exactly this script on this
// console, for its next run.
type ConfirmationRequired struct {
	Statements []engine.Statement
	Token      string
}

func (*ConfirmationRequired) Error() string { return "the script needs confirmation" }

// asks reports whether a statement must be confirmed. A statement the driver
// could not class is asked about like a destructive one (see engine.Effect).
func asks(e engine.Effect) bool {
	return e != engine.EffectRead && e != engine.EffectWrite && e != engine.EffectStructure &&
		e != engine.EffectTransaction && e != engine.EffectSession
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
	Results       []StatementResult
	InTransaction bool
}

// Run splits the script by the console's own rules and runs its statements in
// order, each under the limits, stopping at the first error. A script of more
// than MaxStatements statements is refused with ErrScriptTooLong before
// anything runs. The rows of all results together are bounded by RunBudget:
// the statement whose result uses it up ends with ErrResultTooLarge.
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

	k.mu.Lock()
	runs := k.runs
	k.mu.Unlock()
	var needs []engine.Statement
	for _, st := range statements {
		if asks(st.Effect) {
			needs = append(needs, st)
		}
	}
	if len(needs) > 0 && !k.confirmed(script, confirmation, runs) {
		return nil, &ConfirmationRequired{Statements: needs, Token: k.token(script, runs)}
	}

	k.mu.Lock()
	k.runs++
	k.mu.Unlock()
	ran = true

	out := &RunResult{}
	budget := RunBudget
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
// When a row would pass the budget, the result is cut before it and marked as
// having more rows, and the statement is ended the way a result cut at the row
// limit is: its rows are closed and its outcome closed, which is where a
// driver stops a statement or reads the rest of it off the connection. The
// statement then ends with ErrResultTooLarge, unless ending it brought an
// engine error: that error says what happened to the statement, and it wins.
func runOne(ctx context.Context, ec engine.Console, st engine.Statement, limits engine.Limits, budget *int) ([]Set, error) {
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	outcome, err := ec.Run(ctx, st, limits)
	if err != nil {
		return nil, err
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
		set := Set{Affected: r.Affected, Messages: r.Messages}
		if r.Rows != nil {
			set.Columns = r.Rows.Columns()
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
			rowsErr := r.Rows.Err()
			closeErr := r.Rows.Close()
			if rowsErr == nil {
				rowsErr = closeErr
			}
			if rowsErr != nil {
				_ = outcome.Close()
				return append(sets, set), rowsErr
			}
			if cut {
				sets = append(sets, set)
				if err := outcome.Close(); err != nil {
					return sets, err
				}
				return sets, ErrResultTooLarge
			}
		}
		sets = append(sets, set)
	}
	return sets, outcome.Close()
}
