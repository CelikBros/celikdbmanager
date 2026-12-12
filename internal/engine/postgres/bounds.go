package postgres

import (
	"fmt"
	"strconv"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// maxText bounds every text a session hands out of List, Describe and
// Activity that no tighter bound of the contract covers (see below), and every
// error message: at most 16 KiB of the text, cut at the
// edge of a character, and the mark "…" (three bytes) after a text that was
// cut. Names are not cut: the engine bounds them itself, at 63 bytes
// (NAMEDATALEN less one, "Identifiers and Key Words"), and the labels of an
// enum type are names too ("Enumerated Types"). A comment, a default and an
// error message are not bounded by the engine; the text of a running
// statement is bounded by track_activity_query_size (1 kB unless the server
// says otherwise, "Run-time Statistics").
//
// Where the server can cut a text itself it is asked for textCut characters,
// one more than can fit in maxText's bytes when every character is one byte,
// so that the text arrives already short and a cut one is still seen as cut.
const maxText = 16 << 10

const textCut = "16385"

// maxMessage bounds one message from the server, and so one row (a DataRow
// message holds a whole row, "Message Formats"): 64 MiB. The library's own
// bound is 1 GiB less a byte; the third review's L2 had it hold a 400 MB value
// whole. A message over the bound is refused before its body is read, and
// the library closes the connection (pgproto3's Frontend.SetMaxBodyLen); the
// error says the row was too large (errRowTooLarge). A session's pool opens a
// new connection for the next piece of work; a console cannot go on, its
// connection and any transaction on it being gone.
const maxMessage = 64 << 20

var errRowTooLarge = &engine.Error{Code: engine.CodeConnectionLost, Position: -1, Message: fmt.Sprintf(
	"the server sent a row or message larger than %d MiB, the most this tool takes in one; the connection was closed and cannot be used again, and what the statement did is not known",
	maxMessage>>20)}

// bound bounds a text to maxText.
func bound(s string) string {
	if len(s) <= maxText {
		return s
	}
	return cut(s, maxText) + "…"
}

// The tighter bounds of the contract (engine.ListComment, ColumnText,
// MaxChoices, MaxActivity, ActivityText, ListPage) are asked of the server the
// same way: a text is asked for one character more than its bound in bytes, so
// that a text whose bytes pass the bound always arrives with more bytes than
// the bound (a text of more characters than the bound has at least as many
// bytes), and is cut here at a character's start and flagged (cutText); a list
// is asked for one entry more than its bound.
var (
	listCut     = strconv.Itoa(engine.ListComment + 1)
	columnCut   = strconv.Itoa(engine.ColumnText + 1)
	activityCut = strconv.Itoa(engine.ActivityText + 1)
	choicesCut  = strconv.Itoa(engine.MaxChoices + 1)
	pageCut     = strconv.Itoa(engine.ListPage + 1)
)

// procPage is the most bytes of names one page of a listing of routines holds,
// past the name that reaches it: a routine's name is up to 26,163 bytes
// (procName), so ListPage of them would be about 130 MB. With 4 MiB a page
// stays under the answer's budget of the core even with every byte of the
// names escaped. It is a variable so that a lab test can lower it.
var procPage = 4 << 20

// maxActivity is the most statements Activity hands out. It is a variable so
// that a lab test can lower it (TestActivityIsBoundedOnTheServer).
var maxActivity = engine.MaxActivity

// cutText bounds a text the server already cut to one character over limit.
func cutText(s string, limit int) (string, bool) { return engine.CutText(s, limit) }
