package core

import (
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

const module = "github.com/CelikBros/celikdbmanager"

// coreFiles returns every Go file under internal/core, tests included: a test
// that needs a real engine belongs to the composition root, not here.
func coreFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil || len(files) < 5 {
		t.Fatalf("the core's files were not found: %v %v", files, err)
	}
	return files
}

// driverNames reads, without importing anything, the names an engine goes by
// in this code base: each driver's package directory and the identifier its
// "const ID" declares.
func driverNames(t *testing.T) []string {
	t.Helper()
	dirs, err := os.ReadDir("../engine")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	fset := token.NewFileSet()
	for _, d := range dirs {
		if !d.IsDir() || d.Name() == "conformance" {
			continue
		}
		names = append(names, d.Name())
		sources, _ := filepath.Glob(filepath.Join("../engine", d.Name(), "*.go"))
		for _, src := range sources {
			file, err := parser.ParseFile(fset, src, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, decl := range file.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if name.Name != "ID" || i >= len(vs.Values) {
							continue
						}
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							id, _ := strconv.Unquote(lit.Value)
							names = append(names, id)
						}
					}
				}
			}
		}
	}
	if len(names) < 4 {
		t.Fatalf("the drivers' names were not found: %v", names)
	}
	return names
}

func TestTheCoreImportsNoEngine(t *testing.T) {
	fset := token.NewFileSet()
	for _, name := range coreFiles(t) {
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case path == module+"/internal/drivers",
				strings.HasPrefix(path, module+"/internal/drivers/"),
				strings.HasPrefix(path, module+"/internal/engine/"),
				path == module+"/internal/app":
				t.Errorf("%s imports %q: the core never names an engine", name, path)
			case strings.HasPrefix(path, module+"/"), !strings.Contains(strings.SplitN(path, "/", 2)[0], "."):
				// The contract, the core's own packages and the
				// standard library.
			case strings.HasPrefix(path, "golang.org/x/crypto/"):
			default:
				t.Errorf("%s imports %q, which the core has no use for (a database library?)", name, path)
			}
		}
	}
}

func TestTheCoreContainsNoDriverIdentifier(t *testing.T) {
	names := driverNames(t)
	for _, name := range coreFiles(t) {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ToLower(string(src))
		for _, id := range names {
			if strings.Contains(text, strings.ToLower(id)) {
				t.Errorf("%s contains %q: the core never names an engine", name, id)
			}
		}
	}
}
