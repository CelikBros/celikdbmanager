package postgres

import (
	"embed"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"strings"
	"testing"
)

// sources are the package's files, built into the test program: the lab runs
// it far from the source tree.
//
//go:embed *.go
var sources embed.FS

// codeFiles returns the package's own files, not its tests, by name.
func codeFiles(t *testing.T) map[string][]byte {
	t.Helper()
	names, err := fs.Glob(sources, "*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := sources.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = src
	}
	if len(out) < 5 {
		t.Fatalf("only %d files of the package were found", len(out))
	}
	return out
}

// consoleTexts are the driver's own texts on a console's connection, by name.
var consoleTexts = map[string]string{
	"searchPathText":    searchPathText,
	"holdStringsText":   holdStringsText,
	"isolationText":     isolationText,
	"placeQuery":        placeQuery,
	"timeoutText":       timeoutText(1234),
	"beginReadOnlyText": beginReadOnlyText,
	"commitText":        commitText,
	"rollbackText":      rollbackText,
}

// operatorChars are the characters of PostgreSQL's operators ("Operators",
// "Lexical Structure").
const operatorChars = "+-*/<>=~!@#%^&|`?"

// unqualified returns what in a text the search path could reach: a call, a
// cast, a relation or an operator that is not named with pg_catalog. It
// reads the text with the driver's own lexer. It is honest for texts of the
// forms the driver writes (SELECT of expressions, SET and SHOW of a setting);
// a FROM, a JOIN or a CAST(... AS type) is refused outright rather than
// checked, so a new text of such a form fails here until the check grows.
func unqualified(text string) []string {
	tokens := lex(text, false)
	var found []string
	qualifiedAt := func(i int) bool {
		return i >= 2 && isOther(tokens[i-1], ".") && isWord(tokens[i-2], "PG_CATALOG")
	}
	for _, st := range strings.Split(text, ";") {
		head := strings.ToUpper(strings.TrimSpace(st))
		switch head {
		case "BEGIN READ ONLY", "COMMIT", "ROLLBACK":
			// The console's own read-only transaction: these exact texts
			// name nothing (no call, relation, type or operator), so the
			// search path reaches nothing in them.
			continue
		}
		if head != "" && !strings.HasPrefix(head, "SELECT ") && !strings.HasPrefix(head, "SET ") && !strings.HasPrefix(head, "SHOW ") {
			found = append(found, "a statement that is not SELECT, SET or SHOW: "+st)
		}
	}
	utility := strings.HasPrefix(strings.ToUpper(text), "SET ") || strings.HasPrefix(strings.ToUpper(text), "SHOW ")
	for i, t := range tokens {
		switch t.kind {
		case tokString:
			if strings.Contains(t.word, `\`) || !strings.HasPrefix(t.word, "'") {
				found = append(found, "a string that standard_conforming_strings reads otherwise: "+t.word)
			}
		case tokWord:
			switch t.word {
			case "FROM", "JOIN", "CAST", "INTO", "USING":
				found = append(found, "a form this check does not read: "+t.word)
			}
			if i+1 < len(tokens) && isOther(tokens[i+1], "(") && t.word != "OPERATOR" && !qualifiedAt(i) {
				found = append(found, "a call of "+t.word)
			}
		case tokOther:
			if t.word == ":" && i+1 < len(tokens) && isOther(tokens[i+1], ":") {
				if i+3 >= len(tokens) || !isWord(tokens[i+2], "PG_CATALOG") || !isOther(tokens[i+3], ".") {
					found = append(found, "a cast to a type without pg_catalog")
				}
			}
			if strings.Contains(operatorChars, t.word) && !utility {
				// The only form allowed: OPERATOR(pg_catalog.x).
				j := i
				for j > 0 && strings.Contains(operatorChars, tokens[j-1].word) && tokens[j-1].kind == tokOther {
					j--
				}
				if !(j >= 4 && qualifiedAt(j) && isOther(tokens[j-3], "(") && isWord(tokens[j-4], "OPERATOR")) {
					found = append(found, "an operator without OPERATOR(pg_catalog.…): "+t.word)
				}
			}
		}
	}
	return found
}

// TestTheDriversOwnConsoleTextsNameEverything is the sixth review's A on a
// console's connection: every text the driver sends there names its calls,
// casts and operators with pg_catalog, and the package sends no other text on
// such a connection.
func TestTheDriversOwnConsoleTextsNameEverything(t *testing.T) {
	for name, text := range consoleTexts {
		for _, f := range unqualified(text) {
			t.Errorf("%s: %s", name, f)
		}
	}
	// The check itself catches what it is there for.
	for _, bad := range []string{
		"SELECT set_config('a', 'b', false)",
		"SELECT pg_catalog.lower('a') = 'a'",
		"SELECT 1::oid",
		"SELECT pg_catalog.x(E'\\\\')",
		"SELECT n FROM t",
		"DO 'x'",
	} {
		if len(unqualified(bad)) == 0 {
			t.Errorf("the check passes %q", bad)
		}
	}

	// Every call on a console's connection (a *pgconn.PgConn: Exec,
	// ExecParams, Prepare, ExecPrepared, CopyFrom, CopyTo) in the package's
	// code sends one of the texts above, or the person's own text in send.
	allowed := map[string]bool{}
	for name := range consoleTexts {
		allowed[name] = true
	}
	sends := 0
	for file, src := range codeFiles(t) {
		fset := gotoken.NewFileSet()
		f, err := parser.ParseFile(fset, file, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "Exec", "ExecParams", "Prepare", "ExecPrepared", "CopyFrom", "CopyTo":
				default:
					return true
				}
				// A pool's or a pgx.Conn's calls are not a console's; the
				// console holds a *pgconn.PgConn named conn.
				recv := types(sel.X)
				if !strings.HasSuffix(recv, "conn") {
					return true
				}
				sends++
				if len(call.Args) < 2 {
					t.Errorf("%s: a call without a text", fset.Position(call.Pos()))
					return true
				}
				switch arg := call.Args[1].(type) {
				case *ast.Ident:
					if allowed[arg.Name] || (fn.Name.Name == "send" && arg.Name == "text") {
						return true
					}
				case *ast.CallExpr:
					if id, ok := arg.Fun.(*ast.Ident); ok && allowed[id.Name] {
						return true
					}
				}
				t.Errorf("%s: %s sends a text that is not one of the checked texts", fset.Position(call.Pos()), fn.Name.Name)
				return true
			})
		}
	}
	if sends < 5 {
		t.Errorf("only %d sends were found: the search for them is broken", sends)
	}
}

// types names the receiver of a call as written: c.conn, conn.
func types(x ast.Expr) string {
	switch v := x.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return types(v.X) + "." + v.Sel.Name
	}
	return ""
}
