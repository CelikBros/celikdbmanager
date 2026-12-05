package control

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The control API stands on the registry, beside the HTTP side: it imports
// neither the HTTP side nor the stand-alone way, and nothing in it writes a
// log line, prints, or reaches a file, a terminal or a socket of its own.
func TestThePackageImportsNeitherWayNorLog(t *testing.T) {
	const module = "github.com/CelikBros/celikdbmanager"
	forbidden := map[string]string{
		module + "/internal/core/httpapi":    "the control API stands beside the HTTP side",
		module + "/internal/core/standalone": "the stand-alone way is another way of running",
		"log":                                "nothing that arrives or leaves is logged",
		"log/slog":                           "nothing that arrives or leaves is logged",
		"os":                                 "the control API reaches no file and no terminal",
	}
	// A test program built here and run on another machine (the lab) has no
	// sources beside it; the check is made where the sources are.
	if _, err := os.Stat("control.go"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("the package's sources are not beside this test program")
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if why, bad := forbidden[path]; bad {
				t.Errorf("%s imports %q: %s", name, path, why)
			}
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
	if checked < 2 {
		t.Fatalf("only %d files checked", checked)
	}
}
