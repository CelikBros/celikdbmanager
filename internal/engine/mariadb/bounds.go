package mariadb

import (
	"strconv"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// maxText bounds every text a session hands out of List, Describe and
// Activity that no tighter bound of the contract covers (see below), and every
// error message: at most 16 KiB of the text, cut at the
// edge of a character, and the mark "…" (three bytes) after a text that was
// cut. Names are not cut: the engine bounds them itself, at 64 characters for
// a database, table or column and 128 for a user name ("Identifier Names",
// "CREATE USER", MariaDB). The engine bounds a table's comment at 2048
// characters and a column's at 1024 ("CREATE TABLE", MariaDB), under the
// bound; a default, an ENUM or SET type, and a running statement's text are
// not bounded by the engine.
//
// Where the server can cut a text itself it is asked for textCut characters,
// one more than can fit in maxText's bytes when every character is one byte,
// so that the text arrives already short and a cut one is still seen as cut.
// COLUMN_TYPE is fetched whole, because the choices of an ENUM or SET are read
// from it; Column.Type is then cut to engine.ColumnText and flagged, and
// Column.Choices to engine.MaxChoices (each choice is at most 255 characters,
// "ENUM", MariaDB). The server bounds the whole text itself: a table's
// definition must fit the server's limit, and an ENUM of 65,535 short labels,
// or of 300 labels of 255 characters, is refused with "Table definition is too
// large" (1117), while one of 1,001 labels is made (COLUMN_TYPE of 6,903
// bytes); a SET takes at most 64 members ("SET Data Type", MariaDB; 65 are
// refused with 1097). All checked on the lab's 11.8.9. A generated column's
// expression is not fetched at all: only whether there is one.
const maxText = 16 << 10

const textCut = "16385"

// bound bounds a text to maxText.
func bound(s string) string {
	if len(s) <= maxText {
		return s
	}
	return cut(s, maxText) + "…"
}

// The tighter bounds of the contract (engine.ListComment, ColumnText,
// MaxActivity, ActivityText, ListPage) are asked of the server the same way: a
// text is asked for one character more than its bound in bytes (LEFT counts
// characters, "LEFT", MariaDB), so that a text whose bytes pass the bound
// always arrives with more bytes than the bound, and is cut here at a
// character's start and flagged; a list is asked for one entry more than its
// bound.
var (
	listCut     = strconv.Itoa(engine.ListComment + 1)
	columnCut   = strconv.Itoa(engine.ColumnText + 1)
	activityCut = strconv.Itoa(engine.ActivityText + 1)
	pageCut     = strconv.Itoa(engine.ListPage + 1)
)

// maxActivity is the most statements Activity hands out. It is a variable so
// that a lab test can lower it (TestActivityIsBoundedOnTheServer).
var maxActivity = engine.MaxActivity

// cutText bounds a text the server already cut to one character over limit.
func cutText(s string, limit int) (string, bool) { return engine.CutText(s, limit) }
