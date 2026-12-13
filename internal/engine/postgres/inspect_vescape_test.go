package postgres

import (
	"testing"
)

// The escape \v in a string written E'...' is a vertical tab for the server from 17 on
// and the letter v for 16 and older (the file's head, inspect.go): a
// statement that holds it is refused wherever the string stands, so that no
// value is read as either. A backslash written twice before a v, a \v in a
// standard string, a dollar quote, a quoted name or a comment, and a capital
// \V are not that escape and are not refused for it.
func TestTheVerticalTabEscapeIsRefused(t *testing.T) {
	const reason = "postgresql.transfer.refuse.vertical_tab_escape"
	for name, text := range map[string]string{
		"in a select":          "SELECT E'a\\vb';\n",
		"alone":                "SELECT E'\\v';\n",
		"in pg_dump's call":    "SELECT pg_catalog.set_config(E'search_pat\\v', '', false);\n",
		"in a setting's value": "SET search_path = E'public\\v';\n",
		"in an insert":         "INSERT INTO public.t VALUES (E'\\v');\n",
		"lower-case e":         "SELECT e'\\v';\n",
	} {
		t.Run(name, func(t *testing.T) {
			refusedWith(t, text, reason)
		})
	}
	for name, text := range map[string]string{
		"a backslash written twice": "SELECT E'a\\\\vb';\n",
		"in a standard string":      "SELECT 'a\\vb';\n",
		"in a dollar quote":         "SELECT $q$\\v$q$;\n",
		"in a quoted name":          "SELECT 1 AS \"a\\v\";\n",
		"in a line comment":         "SELECT 1; -- E'\\v'\n",
		"in a block comment":        "SELECT 1 /* E'\\v' */;\n",
		"a capital V":               "SELECT E'\\V';\n",
		"in the rows of a COPY":     "COPY public.t (a) FROM stdin;\na\\vb\n\\.\n",
	} {
		t.Run(name, func(t *testing.T) {
			in := inspectText(t, text)
			for _, r := range in.Refusals {
				if string(r.Reason) == reason {
					t.Fatalf("refused for a text that is not the escape: %+v", r)
				}
			}
		})
	}
}
