package postgres

import (
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The COMMIT the import gives psql after the file (importEnd) stands on a line
// of its own, whatever the file's last line: a file whose last line is a "--"
// comment without a line break passes the inspection (a comment ends at the
// end of its line, and pg_dump's files end with one), and the line break in
// front of the COMMIT ends that comment, so that the COMMIT is read, and run,
// as a statement of its own. Read by the same reading as psql's (the
// inspection), the file followed by importEnd ends with that COMMIT, which the
// inspection names as a statement of a transaction, on the line after the
// file's last. Without the line break the comment would swallow the COMMIT:
// psql would end with status 0, nothing committed.
func TestTheImportsCommitStandsOnALineOfItsOwn(t *testing.T) {
	for _, file := range []string{
		"CREATE TABLE a (b int);\n-- the last line, without a line break",
		"CREATE TABLE a (b int);\n--",
		"CREATE TABLE a (b int); -- a comment after the statement",
		"CREATE TABLE a (b int);",
	} {
		if in := inspectText(t, file); len(in.Refusals) != 0 {
			t.Fatalf("%q is refused: %+v", file, in.Refusals)
		}
		in := inspectText(t, file+importEnd)
		lines := int64(1)
		for _, c := range file {
			if c == '\n' {
				lines++
			}
		}
		if len(in.Refusals) != 1 || in.Refusals[0].Rule != engine.RefuseTransaction || in.Refusals[0].Line != lines+1 {
			t.Errorf("%q and the import's end: %+v, want the COMMIT alone on line %d", file, in.Refusals, lines+1)
		}
	}
	// A file that ends inside a block comment or a string would swallow the
	// COMMIT, line break or not: the inspection refuses it.
	for _, file := range []string{"CREATE TABLE a (b int);\n/* open", "CREATE TABLE a (b int);\nSELECT 'open"} {
		if in := inspectText(t, file); len(in.Refusals) == 0 {
			t.Errorf("%q is let through", file)
		}
	}
}
