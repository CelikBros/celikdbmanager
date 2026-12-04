package mariadb

// maxText bounds every text a session hands out of List, Describe and
// Activity, and every error message: at most 16 KiB of the text, cut at the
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
// from it; Column.Type is then cut, Column.Choices is not (each choice is at
// most 255 characters, "ENUM", MariaDB). A generated column's expression is
// not fetched at all: only whether there is one.
const maxText = 16 << 10

const textCut = "16385"

// bound bounds a text to maxText.
func bound(s string) string {
	if len(s) <= maxText {
		return s
	}
	return cut(s, maxText) + "…"
}
