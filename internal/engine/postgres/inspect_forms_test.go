package postgres

import (
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// COPY rows end where psql and the server both end them: at a line that is
// "\." alone. A line either could end them at otherwise is refused, and
// nothing after it is taken as rows' end. Rows that run to the end of the file
// are refused: psql would take the end the import writes after the file
// (Command.InputEnd) as rows.
func TestCopyRowsEndOnlyWherePsqlAndTheServerAgree(t *testing.T) {
	const head = "COPY a (b) FROM stdin;\n"
	for _, c := range []struct {
		name, rows string
		ok         bool
		count      int64 // rows counted, when ok
		after      int64 // statements after the rows, when ok
	}{
		{"end with a line feed", "1\n2\n\\.\nCREATE TABLE z (a int);\n", true, 2, 1},
		{"end at the end of the file without a line feed", "1\n2\n\\.", false, 0, 0},
		{"rows to the end of the file", "1\n2\n", false, 0, 0},
		{"escaped backslash before a point", "a\\\\.\n\\.\n", true, 1, 0},
		{"backslash point inside an escape run", "\\\\\\\\.x\n\\.\n", true, 1, 0},
		{"end with a carriage return", "1\n\\.\r\nCREATE TABLE z (a int);\n", false, 0, 0},
		{"end with a space", "1\n\\. \nGRANT ALL ON a TO PUBLIC;\n", false, 0, 0},
		{"end with a tab", "1\n\\.\t\n", false, 0, 0},
		{"lone carriage return then more", "1\n\\.\rGRANT ALL ON a TO PUBLIC;\n", false, 0, 0},
		{"point after text", "x\\.\nGRANT ALL ON a TO PUBLIC;\n\\.\n", false, 0, 0},
		{"indented end", " \\.\nGRANT ALL ON a TO PUBLIC;\n\\.\n", false, 0, 0},
		{"backslash at the line's end", "x\\\n\\.\nGRANT ALL ON a TO PUBLIC;\n\\.\n", false, 0, 0},
		{"rows ended by carriage returns", "1\r\n2\r\n\\.\n", false, 0, 0},
		{"carriage return inside a row", "1\r2\n\\.\n", false, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := inspectText(t, head+c.rows)
			if !c.ok {
				if len(in.Refusals) == 0 || in.Refusals[0].Reason != "postgresql.transfer.refuse.copy_end" || in.Refusals[0].Line < 2 {
					t.Fatalf("not refused as a rows' end: %+v", in)
				}
				return
			}
			if len(in.Refusals) != 0 || in.Rows != c.count || in.Statements != 1+c.after {
				t.Fatalf("%+v", in)
			}
		})
	}
}

// psql and the server end a "--" comment at a line feed or a carriage
// return, so a statement after a carriage return is read as one; a form feed
// or a vertical tab ends nothing.
func TestACommentEndsAtACarriageReturn(t *testing.T) {
	in := inspectText(t, "-- x\rGRANT ALL ON SCHEMA public TO PUBLIC;\n")
	if len(in.Refusals) == 0 || in.Refusals[0].Rule != engine.RefuseRights {
		t.Fatalf("the statement after a carriage return is not seen: %+v", in)
	}
	in = inspectText(t, "CREATE TABLE a (b int); -- x\r\\! id\n")
	if len(in.Refusals) == 0 || in.Refusals[0].Rule != engine.RefuseClientCommand {
		t.Fatalf("the command after a carriage return is not seen: %+v", in)
	}
	for _, sep := range []string{"\f", "\v"} {
		in = inspectText(t, "-- x"+sep+"GRANT ALL ON SCHEMA public TO PUBLIC;\nCREATE TABLE a (b int);\n")
		if len(in.Refusals) != 0 || in.Statements != 1 {
			t.Fatalf("%q ends a comment: %+v", sep, in)
		}
	}
}

// Names and strings with Unicode escapes are refused; strings written E'...'
// are read with their escapes decoded, as the server reads them.
func TestEscapedTextIsReadAsTheServerReadsIt(t *testing.T) {
	for _, text := range []string{
		"SELECT pg_catalog.set_config(U&'rol\\0065', 'x', false);\n",
		"CREATE TABLE U&\"a\\0062\" (c int);\n",
		"CREATE TABLE a (b text DEFAULT u&'x');\n",
		"CREATE VIEW v AS SELECT U&'d\\0061ta' UESCAPE '!' AS c;\n",
	} {
		in := inspectText(t, text)
		if len(in.Refusals) == 0 || in.Refusals[0].Reason != "postgresql.transfer.refuse.unicode" {
			t.Errorf("%q: %+v", text, in)
		}
	}
	for _, c := range []struct {
		text string
		ok   bool
	}{
		{"SET client_encoding = E'\\x55TF8';\n", true},
		{"SET client_encoding = E'\\125\\124\\106\\070';\n", true},
		{"SET client_encoding = E'\\u0055TF8';\n", true},
		{"SET client_encoding = E'SQL\\x5fASCII';\n", false},
		{"SET client_encoding = E'SQL\\137ASCII';\n", false},
		{"SET client_encoding = E'SQL\\U0000005FASCII';\n", false},
		{"SELECT pg_catalog.set_config(E'rol\\x65', 'x', false);\n", false},
		{"SET standard_conforming_strings = E'o\\x66f';\n", false},
		{"SET standard_conforming_strings = E'\\o\\x6e';\n", true},
	} {
		in := inspectText(t, c.text)
		if (len(in.Refusals) == 0) != c.ok {
			t.Errorf("%q: %+v", c.text, in)
		}
	}
	if got := decodeEscapes(`a\b\f\n\r\t\101\x4a\x4\u00e7\U0001F600\q\u12`); got != "a\b\f\n\r\tAJ\x04ç😀q\\u12" {
		t.Errorf("decoded %q", got)
	}
}

// Handing an object to another role, and a function that runs with the
// importing user's rights whoever calls it, are refused; a column or a
// constraint named owner is not.
func TestOwnersAndDefinersAreRefused(t *testing.T) {
	for _, c := range []struct {
		text, rule string
	}{
		{"ALTER TABLE a OWNER TO evil;\n", engine.RefuseRights},
		{"ALTER FUNCTION f() OWNER TO CURRENT_USER;\n", engine.RefuseRights},
		{"ALTER SCHEMA s OWNER TO evil;\n", engine.RefuseRights},
		{"CREATE SCHEMA s AUTHORIZATION evil;\n", engine.RefuseRights},
		{"CREATE SCHEMA AUTHORIZATION evil;\n", engine.RefuseRights},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY DEFINER AS $$ SELECT 1 $$;\n", engine.RefuseDefiner},
		{"CREATE PROCEDURE p() LANGUAGE sql EXTERNAL SECURITY DEFINER AS $$ SELECT 1 $$;\n", engine.RefuseDefiner},
		{"ALTER FUNCTION f() SECURITY DEFINER;\n", engine.RefuseDefiner},
	} {
		in := inspectText(t, c.text)
		if len(in.Refusals) == 0 || in.Refusals[0].Rule != c.rule {
			t.Errorf("%q: %+v", c.text, in)
		}
	}
	for _, text := range []string{
		"ALTER TABLE a RENAME owner TO boss;\n",
		"ALTER TABLE a RENAME COLUMN owner TO boss;\n",
		"ALTER TABLE a RENAME CONSTRAINT owner TO boss;\n",
		"ALTER TYPE t RENAME ATTRIBUTE owner TO boss;\n",
		"CREATE TABLE a (owner text, b int);\n",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY INVOKER AS $$ SELECT 1 $$;\n",
		"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1 $$;\n",
	} {
		in := inspectText(t, text)
		if len(in.Refusals) != 0 {
			t.Errorf("%q: %+v", text, in)
		}
	}
}

// Code the file defines is counted, whatever its body says: the user's own
// rights decide what it may do when it runs.
func TestCodeIsCounted(t *testing.T) {
	in := inspectText(t, dumpSample)
	if in.Code != 3 {
		t.Fatalf("code %d in the dump sample, want its two functions and its trigger", in.Code)
	}
	in = inspectText(t, "CREATE FUNCTION g() RETURNS void LANGUAGE sql AS 'GRANT ALL ON SCHEMA public TO PUBLIC';\n"+
		"CREATE OR REPLACE PROCEDURE p() LANGUAGE sql AS $$ SELECT 1 $$;\n"+
		"CREATE CONSTRAINT TRIGGER c AFTER INSERT ON a FOR EACH ROW EXECUTE FUNCTION g();\n"+
		"CREATE RULE r AS ON INSERT TO a DO INSTEAD NOTHING;\n"+
		"CREATE TABLE b (c int);\nCREATE VIEW v AS SELECT 1;\n")
	if len(in.Refusals) != 0 || in.Code != 4 {
		t.Fatalf("%+v", in)
	}
	if in = inspectText(t, "CREATE TABLE b (c int);\n"); in.Code != 0 {
		t.Fatalf("%+v", in)
	}
	if !strings.Contains(dumpSample, "CREATE TRIGGER") {
		t.Fatal("the sample lost its trigger")
	}
}
