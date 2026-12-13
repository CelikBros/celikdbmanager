package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/CelikBros/celikdbmanager"

// thisFile is this test. It is the one file of the core that spells the
// engines' names, to look for them everywhere else.
const thisFile = "architecture_test.go"

// engineNames are the names of the first three engines in their usual
// spellings, compared without case.
var engineNames = []string{"postgres", "postgresql", "mariadb", "mysql", "sqlite"}

// coreFiles returns every Go file under internal/core, tests included (a test
// that needs a real engine belongs to the composition root, not here), except
// this one.
func coreFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") && path != thisFile {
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

// coreDependencies lists every package the core's packages and their tests
// depend on, directly or through others, on one system, as the go command
// resolves them; the standard library is left out.
func coreDependencies(t *testing.T, goos string) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", "-test", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./...")
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH=amd64", "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("go list: %v\n%s", err, stderr)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		// A package compiled for a test is listed as "p [p.test]"; the
		// test's main package as "p.test".
		path, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		path = strings.TrimSuffix(path, ".test")
		if path != "" {
			seen[path] = true
		}
	}
	deps := make([]string, 0, len(seen))
	for path := range seen {
		deps = append(deps, path)
	}
	sort.Strings(deps)
	return deps
}

// allowedDependency says whether the core may depend on a package that is not
// part of the standard library.
func allowedDependency(path string) bool {
	switch {
	case path == module+"/internal/core", strings.HasPrefix(path, module+"/internal/core/"):
		return true
	case path == module+"/internal/engine": // the contract, not a driver
		return true
	case path == module+"/internal/product":
		return true
	case strings.HasPrefix(path, "golang.org/x/crypto/"):
		return true
	case path == "golang.org/x/sys/cpu":
		// golang.org/x/crypto's own dependency, to choose its assembly
		// code by what the processor offers.
		return true
	case path == "golang.org/x/sys/unix":
		// The system calls the standard library does not offer on every
		// processor: the runner's files in memory on Linux (memfd_create,
		// its seals). It depends on the standard library only.
		return true
	}
	return false
}

// The core never depends on an engine: not on a driver, not on the list of
// drivers, not on a database library, and not on a package of this module
// that might depend on one of those. The whole list of what it depends on,
// through every package in between, is checked, for each system the program
// is built for, so that a file built only on one system cannot hide an import.
func TestTheCoreDependsOnNoEngine(t *testing.T) {
	for _, goos := range []string{"windows", "linux", "darwin"} {
		deps := coreDependencies(t, goos)
		found := map[string]bool{}
		for _, path := range deps {
			found[path] = true
			if !allowedDependency(path) {
				t.Errorf("%s: the core depends on %q: the core never names an engine, and needs nothing beyond "+
					"the standard library, the contract, its own packages and golang.org/x/crypto", goos, path)
			}
		}
		// The list is the whole one: it holds what the core reaches only
		// through others.
		for _, want := range []string{module + "/internal/core/httpapi", module + "/internal/engine", "golang.org/x/crypto/argon2"} {
			if !found[want] {
				t.Fatalf("%s: the dependencies were not all listed; %q is missing from %v", goos, want, deps)
			}
		}
	}
}

// The dependency list above holds only what the go command builds: a file built
// for one processor, or behind a build tag of its own, is left out of it. So the
// imports of every Go file under internal/core, tests included, are also read
// from the file itself, whatever its build constraints say, and checked against
// the same list. An import of the standard library is told apart by its first
// element, which has no dot; every other import (a module path always starts
// with a domain) must be allowed.
func TestEveryCoreFileImportsOnlyWhatIsAllowed(t *testing.T) {
	fset := token.NewFileSet()
	for _, name := range append(coreFiles(t), thisFile) {
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			first, _, _ := strings.Cut(path, "/")
			standard := !strings.Contains(first, ".") && path != "C"
			if !standard && !allowedDependency(path) {
				t.Errorf("%s imports %q: the core never names an engine, and needs nothing beyond the standard "+
					"library, the contract, its own packages and golang.org/x/crypto", name, path)
			}
		}
	}
}

// The HTTP side reaches a sign-in only through the way the program runs
// (httpapi's signins): the server, its shared routes and the seam itself never
// import the stand-alone sign-in, so that another way of running can take its
// place without a change to them. The stand-alone way's own files (its routes,
// its options, the wire format of its store's errors and connections) may.
func TestTheHTTPSidesSharedFilesNameNoWayOfRunning(t *testing.T) {
	fset := token.NewFileSet()
	for _, name := range []string{"server.go", "routes.go", "signins.go"} {
		file, err := parser.ParseFile(fset, filepath.Join("httpapi", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, imp := range file.Imports {
			if path, _ := strconv.Unquote(imp.Path.Value); path == module+"/internal/core/standalone" {
				t.Errorf("httpapi/%s imports %q: the shared part of the HTTP side reaches a sign-in only through signins",
					name, path)
			}
		}
	}
}

// The scan below guards against an engine's name written by accident. It is no
// guard against an author who hides the name (writes it in parts joined
// together, or with an escape); review is.
func TestTheCoreContainsNoDriverIdentifier(t *testing.T) {
	names := append(driverNames(t), engineNames...)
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
