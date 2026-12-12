package panel

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The registry stands beneath the HTTP side, beside the stand-alone way: it
// imports neither (the HTTP side's adapter sits on it), and nothing in it
// writes a log line or reaches the terminal, a file or the network.
func TestThePackageImportsNeitherWayNorLog(t *testing.T) {
	const module = "github.com/CelikBros/celikdbmanager"
	forbidden := map[string]string{
		module + "/internal/core/httpapi":    "the HTTP side sits on the registry, not under it",
		module + "/internal/core/standalone": "the stand-alone way is another way of running",
		"log":                                "the registry writes no log line",
		"log/slog":                           "the registry writes no log line",
		"os":                                 "the registry reaches no file and no terminal",
		"net":                                "the registry knows no socket",
		"net/http":                           "the registry knows no HTTP",
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) < 3 {
		t.Fatalf("the package's files were not found: %v %v", files, err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if why, bad := forbidden[path]; bad {
				t.Errorf("%s imports %q: %s", name, path, why)
			}
		}
	}
	if checked < 3 {
		t.Fatalf("only %d files checked", checked)
	}
}

// Nothing in the package prints: no call of fmt's Print and Fprint
// functions, nor of the built-in print and println.
func TestThePackagePrintsNothing(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				if fn.Name == "print" || fn.Name == "println" {
					t.Errorf("%s: %s calls %s", name, fset.Position(call.Pos()), fn.Name)
				}
			case *ast.SelectorExpr:
				if x, ok := fn.X.(*ast.Ident); ok && x.Name == "fmt" &&
					(strings.HasPrefix(fn.Sel.Name, "Print") || strings.HasPrefix(fn.Sel.Name, "Fprint")) {
					t.Errorf("%s: %s calls fmt.%s", name, fset.Position(call.Pos()), fn.Sel.Name)
				}
			}
			return true
		})
	}
}
