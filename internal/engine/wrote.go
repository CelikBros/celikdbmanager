package engine

import (
	"crypto/sha256"
	"sync"
)

// A statement a driver classes EffectRead may still write: it may call a
// function, or read a view whose rules or functions act, which the person, or
// another account, wrote, and nothing in the text tells. So a console runs such
// a statement, when the person has no transaction open, inside a read-only
// transaction of its own (each driver says how, and what the engine lets
// through it). When the server refuses the statement there for writing,
// nothing was changed, and the statement is answered with ReadWrote: from
// then on the session's consoles class that text EffectUnknown (Wrote), so
// that run again it is asked about like any statement the driver cannot tell,
// and once confirmed it runs as written, outside such a transaction. Inside a
// transaction the person opened nothing of this applies.

// Wrote remembers the texts of statements that a console ran as reads and the
// server refused for writing, for one session. Its methods may be called at
// once. It keeps at most MaxWrote texts, by their SHA-256; the oldest is
// forgotten first, and a forgotten text is refused once more before it asks.
type Wrote struct {
	mu    sync.Mutex
	set   map[[32]byte]bool
	order [][32]byte
}

// MaxWrote bounds the texts one session remembers.
const MaxWrote = 1024

// Add remembers text.
func (w *Wrote) Add(text string) {
	sum := sha256.Sum256([]byte(text))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.set == nil {
		w.set = make(map[[32]byte]bool)
	}
	if w.set[sum] {
		return
	}
	if len(w.order) == MaxWrote {
		delete(w.set, w.order[0])
		w.order = w.order[1:]
	}
	w.set[sum] = true
	w.order = append(w.order, sum)
}

// Has reports whether text is remembered. A nil Wrote remembers nothing.
func (w *Wrote) Has(text string) bool {
	if w == nil {
		return false
	}
	sum := sha256.Sum256([]byte(text))
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.set[sum]
}

// Class is e, or EffectUnknown for a remembered text that the driver classes
// a read or a change of the session (a query that sets a variable or takes a
// lock as well, which a console also runs read-only).
func (w *Wrote) Class(text string, e Effect) Effect {
	if (e == EffectRead || e == EffectSession) && w.Has(text) {
		return EffectUnknown
	}
	return e
}

// DetailReadWrote is the word of Error.Details with CodeStatement that marks
// ReadWrote's answer: a read the server refused for writing, which, run again,
// is asked about. It is the one mark a caller (a screen, the conformance
// suite's Exec) tells that answer by, whatever the engine: the engine's own
// error code (Error.State) differs from engine to engine, and any other
// CodeStatement is a statement that failed of itself, which run again fails
// again.
const DetailReadWrote = "read_wrote"

// ReadWrote is a console's answer to a statement it ran as a read, inside a
// read-only transaction of its own, which the server refused for writing.
// words are the server's own. Nothing was changed. Its Details are
// DetailReadWrote alone.
func ReadWrote(words, state string) *Error {
	return &Error{Code: CodeStatement, State: state, Position: -1, Details: []string{DetailReadWrote}, Message: "nothing was changed: the statement reads as " +
		"a read, and the console ran it in a read-only transaction, which the server refused because the statement " +
		"would write (a function it calls, or a view, rule or trigger it reaches, changes something): " + words +
		". Run it again: it is then asked about as a statement whose effect cannot be told, and once confirmed it runs " +
		"as written"}
}
