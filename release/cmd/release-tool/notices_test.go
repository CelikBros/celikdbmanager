package main

import (
	"bytes"
	"debug/buildinfo"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// fakeWeb makes a screens' folder with packages installed, as the build's
// install leaves them (package.json, a licence file, the module), and the
// bundler's account of a bundle that holds modules (ids as the screens'
// build writes them) besides the screens' own two. Every package is under
// MIT at version 1.0.0; a test changes what it needs.
func fakeWeb(t *testing.T, modules ...string) (web, account string) {
	t.Helper()
	web = filepath.Join(t.TempDir(), "web")
	ids := []string{"index.html", "src/main.tsx"}
	for _, id := range modules {
		ids = append(ids, id)
		dir, err := packageDir(id)
		if err != nil || dir == "" {
			t.Fatalf("%q: %q %v", id, dir, err)
		}
		install(t, web, dir, "1.0.0", "MIT", map[string]string{"LICENSE": mitText})
		file, _, _ := strings.Cut(strings.TrimPrefix(id, "\x00"), "?")
		if !strings.HasPrefix(id, "\x00") {
			writeFile(t, filepath.Join(web, filepath.FromSlash(file)), "export {}\n")
		}
	}
	return web, writeAccount(t, web, ids)
}

// install puts a package at dir (node_modules/NAME) under web.
func install(t *testing.T, web, dir, version, declared string, files map[string]string) {
	t.Helper()
	full := filepath.Join(web, filepath.FromSlash(dir))
	name := dir[strings.LastIndex(dir, "node_modules/")+len("node_modules/"):]
	pj := map[string]string{"name": name, "version": version}
	if declared != "" {
		pj["license"] = declared
	}
	data, _ := json.Marshal(pj)
	writeFile(t, filepath.Join(full, "package.json"), string(data))
	for f, text := range files {
		writeFile(t, filepath.Join(full, f), text)
	}
}

func writeAccount(t *testing.T, web string, ids []string) string {
	t.Helper()
	sort.Strings(ids)
	data, _ := json.Marshal(bundleAccount{Modules: ids})
	p := filepath.Join(filepath.Dir(web), "bundle.json")
	writeFile(t, p, string(data))
	return p
}

func writeFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func names(list []notice) string {
	var out []string
	for _, n := range list {
		out = append(out, n.name+"@"+n.version+":"+n.licence)
	}
	return strings.Join(out, " ")
}

// The packages listed are those the bundle holds code of: a module in a
// package's folder (scoped or not, nested or not), with a query or not, and
// the bundler's own made module named after its package. The screens' own
// modules and a package only the build runs are not listed.
func TestScreenPackagesAreWhatTheBundleHolds(t *testing.T) {
	web, account := fakeWeb(t, "node_modules/fakelib/index.js", "node_modules/fakelib/lib/more.js?commonjs=1", "node_modules/fakelib/index.js?from=../../elsewhere", "node_modules/@scope/pkg/dist/a.js", "node_modules/outer/node_modules/inner/i.js", "\x00fakert/runtime.js")
	// Installed and not bundled: a tool the build runs.
	install(t, web, "node_modules/faketool", "9.9.9", "MIT", map[string]string{"LICENSE": mitText})
	pkgs, err := screenPackages(web, account)
	if err != nil {
		t.Fatal(err)
	}
	want := "@scope/pkg@1.0.0:MIT fakelib@1.0.0:MIT fakert@1.0.0:MIT inner@1.0.0:MIT"
	if got := names(pkgs); got != want {
		t.Fatalf("listed %s\nwant   %s", got, want)
	}
}

// A dependency the screens start to use is listed as soon as the bundle
// holds its code.
func TestAddingADependencyListsIt(t *testing.T) {
	web, account := fakeWeb(t, "node_modules/fakelib/index.js")
	install(t, web, "node_modules/newlib", "3.1.4", "ISC", map[string]string{"LICENSE": iscText})
	before, err := screenPackages(web, account)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(names(before), "newlib") {
		t.Fatalf("listed before it is bundled: %s", names(before))
	}
	account = writeAccount(t, web, []string{"index.html", "src/main.tsx", "node_modules/fakelib/index.js", "node_modules/newlib/index.js"})
	after, err := screenPackages(web, account)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(after), "fakelib@1.0.0:MIT newlib@3.1.4:ISC"; got != want {
		t.Fatalf("listed %s, want %s", got, want)
	}
}

// Every way the screens' packages cannot be told soundly fails the build
// and names the module or package.
func TestScreenPackagesRefusals(t *testing.T) {
	cases := []struct {
		name   string
		module string
		change func(web string)
		want   string
	}{
		{"a package without a licence file", "node_modules/bare/index.js", func(web string) {
			os.Remove(filepath.Join(web, "node_modules", "bare", "LICENSE"))
		}, "the package bare 1.0.0 has no licence file"},
		{"two licence files that differ", "node_modules/two/index.js", func(web string) {
			writeFile(t, filepath.Join(web, "node_modules", "two", "LICENSE-ISC"), iscText)
		}, "licence files that differ (LICENSE, LICENSE-ISC)"},
		{"an unknown licence", "node_modules/odd/index.js", func(web string) {
			writeFile(t, filepath.Join(web, "node_modules", "odd", "LICENSE"), unknownText)
		}, "the package odd 1.0.0: its licence file LICENSE is not recognised"},
		{"a declared licence the file does not say", "node_modules/claims/index.js", func(web string) {
			install(t, web, "node_modules/claims", "1.0.0", "ISC", map[string]string{"LICENSE": mitText})
		}, "declares the licence \"ISC\", its licence file LICENSE is MIT"},
		{"a package that names itself otherwise", "node_modules/alias/index.js", func(web string) {
			writeFile(t, filepath.Join(web, "node_modules", "alias", "package.json"), `{"name":"other","version":"1.0.0"}`)
		}, "names itself \"other\""},
		{"a package with no version", "node_modules/nover/index.js", func(web string) {
			writeFile(t, filepath.Join(web, "node_modules", "nover", "package.json"), `{"name":"nover"}`)
		}, "names itself \"nover\" \"\""},
	}
	for _, c := range cases {
		web, account := fakeWeb(t, c.module)
		c.change(web)
		if _, err := screenPackages(web, account); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (want %q)", c.name, err, c.want)
		}
	}
	// Modules the account names that belong to no package of the screens'
	// folder.
	for _, c := range []struct{ id, want string }{
		{"../elsewhere/x.js", "outside the screens' folder"},
		{"src/../../x.js", "not a plain path"},
		{"C:/Users/x/node_modules/a/b.js", "not a plain path"},
		{"/home/x/node_modules/a/b.js", "not a plain path"},
		{"\x00helpers.js", "names no package"},
		{"node_modules/onlyname", "names no package"},
		{"\x00ghost/runtime.js", "no installed package"},
		{"node_modules/ghost/index.js", "no installed package"},
	} {
		web, _ := fakeWeb(t, "node_modules/fakelib/index.js")
		account := writeAccount(t, web, []string{"index.html", c.id})
		if _, err := screenPackages(web, account); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("the module %q: %v (want %q)", c.id, err, c.want)
		}
	}
	web, _ := fakeWeb(t, "node_modules/fakelib/index.js")
	if _, err := screenPackages(web, writeAccount(t, web, nil)); err == nil || !strings.Contains(err.Error(), "names no module") {
		t.Errorf("an empty account: %v", err)
	}
	writeFile(t, filepath.Join(filepath.Dir(web), "bad.json"), "[1,2]")
	if _, err := screenPackages(web, filepath.Join(filepath.Dir(web), "bad.json")); err == nil {
		t.Error("an account of another shape was read")
	}
	// Two licence files with the same text are one licence.
	web, account := fakeWeb(t, "node_modules/twice/index.js")
	writeFile(t, filepath.Join(web, "node_modules", "twice", "LICENSE.md"), strings.ReplaceAll(mitText, "\n", "\r\n"))
	if pkgs, err := screenPackages(web, account); err != nil || names(pkgs) != "twice@1.0.0:MIT" {
		t.Errorf("two copies of one licence: %s %v", names(pkgs), err)
	}
}

// The real program's modules: the standard library of the toolchain that
// built it and every module its build information lists, each with its
// licence recognised; for a module under MPL-2.0, where its source is.
func TestGoModulesOfTheRealProgram(t *testing.T) {
	program := buildProgram(t, "0.1.0")
	goroot, modcache := goEnv(t)
	mods, err := goModules(program, goroot, modcache)
	if err != nil {
		t.Fatal(err)
	}
	bi, err := buildinfo.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) != len(bi.Deps)+1 || mods[0].version != runtime.Version() || mods[0].licence != idBSD3 {
		t.Fatalf("%d modules for %d dependencies: %s", len(mods), len(bi.Deps), names(mods))
	}
	for i, d := range bi.Deps {
		m := mods[i+1]
		if m.name != d.Path || m.version != d.Version || len(m.text) == 0 {
			t.Errorf("%s %s: %+v", d.Path, d.Version, m)
		}
		if (m.licence == idMPL2) != (m.source != "") || (m.source != "" && !strings.Contains(m.source, d.Sum)) {
			t.Errorf("%s: licence %s, source %q", d.Path, m.licence, m.source)
		}
	}
	t.Logf("modules: %s", names(mods))

	// A module cache that lacks a module's licence, or holds another
	// licence for it, and a GOROOT of another version, fail and name it.
	fake := t.TempDir()
	for _, d := range bi.Deps {
		dir := filepath.Join(fake, filepath.FromSlash(escapeModule(d.Path))+"@"+escapeModule(d.Version))
		writeFile(t, filepath.Join(dir, "LICENSE"), mitText)
	}
	if _, err := goModules(program, goroot, fake); err != nil {
		t.Fatalf("a module cache with every licence: %v", err)
	}
	first := bi.Deps[0]
	firstDir := filepath.Join(fake, filepath.FromSlash(escapeModule(first.Path))+"@"+escapeModule(first.Version))
	writeFile(t, filepath.Join(firstDir, "COPYING"), unknownText)
	if _, err := goModules(program, goroot, fake); err == nil || !strings.Contains(err.Error(), first.Path+" "+first.Version+" has licence files that differ") {
		t.Errorf("two licences for %s: %v", first.Path, err)
	}
	os.Remove(filepath.Join(firstDir, "COPYING"))
	writeFile(t, filepath.Join(firstDir, "LICENSE"), unknownText)
	if _, err := goModules(program, goroot, fake); err == nil || !strings.Contains(err.Error(), first.Path+" "+first.Version+": its licence file LICENSE is not recognised") {
		t.Errorf("an unknown licence for %s: %v", first.Path, err)
	}
	os.Remove(filepath.Join(firstDir, "LICENSE"))
	if _, err := goModules(program, goroot, fake); err == nil || !strings.Contains(err.Error(), first.Path+" "+first.Version+" has no licence file") {
		t.Errorf("no licence for %s: %v", first.Path, err)
	}
	os.RemoveAll(firstDir)
	if _, err := goModules(program, goroot, fake); err == nil || !strings.Contains(err.Error(), first.Path) {
		t.Errorf("no folder for %s: %v", first.Path, err)
	}
	otherRoot := t.TempDir()
	writeFile(t, filepath.Join(otherRoot, "VERSION"), "go1.0\ntime x\n")
	if _, err := goModules(program, otherRoot, modcache); err == nil || !strings.Contains(err.Error(), "go1.0") {
		t.Errorf("a GOROOT of another version: %v", err)
	}
}

// The notices are a function of what they are made from: the same bytes
// twice, LF line ends, every list in the order of the names, and nothing of
// the building computer's folders.
func TestNoticesAreDeterministic(t *testing.T) {
	program := buildProgram(t, "0.1.0")
	goroot, modcache := goEnv(t)
	web, account := fakeWeb(t, "node_modules/zlast/a.js", "node_modules/afirst/b.js", "\x00mid/runtime.js")
	one, err := makeNotices(program, goroot, modcache, web, account)
	if err != nil {
		t.Fatal(err)
	}
	two, err := makeNotices(program, goroot, modcache, web, account)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(one, two) {
		t.Fatal("two runs gave different notices")
	}
	text := string(one)
	if strings.Contains(text, "\r") {
		t.Fatal("the notices hold a carriage return")
	}
	for _, folder := range []string{goroot, modcache, web, filepath.ToSlash(modcache), filepath.ToSlash(web), os.TempDir()} {
		if strings.Contains(text, folder) {
			t.Fatalf("the notices name the folder %s", folder)
		}
	}
	// The entries, in order.
	var heads []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, kindModule+": ") || strings.HasPrefix(line, kindPackage+": ") {
			heads = append(heads, line)
		}
	}
	var mods, pkgs []string
	for _, h := range heads {
		if name, ok := strings.CutPrefix(h, kindPackage+": "); ok {
			pkgs = append(pkgs, name)
		} else {
			mods = append(mods, strings.TrimPrefix(h, kindModule+": "))
		}
	}
	if !sort.StringsAreSorted(mods) || strings.Join(pkgs, " ") != "afirst mid zlast" {
		t.Fatalf("the order: modules %v, packages %v", mods, pkgs)
	}
	if err := noticesCover(mustRead(t, program), one); err != nil {
		t.Fatalf("the notices do not cover the program: %v", err)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// An MPL-2.0 package says where the source of exactly its version is, from
// the lockfile; without that, the build fails. The licence's text is not in
// the repository: it is the copy of a module the program links, when one is
// under MPL-2.0.
func TestAnMPLPackageSaysWhereItsSourceIs(t *testing.T) {
	program := buildProgram(t, "0.1.0")
	goroot, modcache := goEnv(t)
	mods, err := goModules(program, goroot, modcache)
	if err != nil {
		t.Fatal(err)
	}
	var mpl []byte
	for _, m := range mods {
		if m.licence == idMPL2 {
			mpl = m.text
		}
	}
	if mpl == nil {
		t.Skip("no module the program links is under MPL-2.0, so no copy of its text is at hand")
	}
	web, account := fakeWeb(t, "node_modules/fakelib/index.js")
	install(t, web, "node_modules/fakelib", "1.0.0", idMPL2, map[string]string{"LICENSE": string(mpl)})
	if _, err := screenPackages(web, account); err == nil || !strings.Contains(err.Error(), "the lockfile that would say where its source is cannot be read") {
		t.Fatalf("no lockfile: %v", err)
	}
	writeFile(t, filepath.Join(web, "package-lock.json"), `{"packages":{}}`)
	if _, err := screenPackages(web, account); err == nil || !strings.Contains(err.Error(), "the lockfile does not say where its source is") {
		t.Fatalf("a lockfile without the package: %v", err)
	}
	writeFile(t, filepath.Join(web, "package-lock.json"), `{"packages":{"node_modules/fakelib":{"version":"1.0.0","resolved":"https://packages.example/fakelib-1.0.0.tgz","integrity":"sha512-AAAA"}}}`)
	pkgs, err := screenPackages(web, account)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 1 || pkgs[0].source != "the package archive https://packages.example/fakelib-1.0.0.tgz, integrity sha512-AAAA" {
		t.Fatalf("%+v", pkgs)
	}
	writeFile(t, filepath.Join(web, "package-lock.json"), `{"packages":{"node_modules/fakelib":{"version":"1.0.1","resolved":"https://packages.example/fakelib-1.0.1.tgz","integrity":"sha512-AAAA"}}}`)
	if _, err := screenPackages(web, account); err == nil {
		t.Fatal("a lockfile entry of another version was taken")
	}
	text := renderNotices(nil, pkgs)
	if !bytes.Contains(text, []byte("\nSource of this version: the package archive https://packages.example/fakelib-1.0.0.tgz")) {
		t.Fatalf("the notices do not say where the source is:\n%s", text[:400])
	}
}

// A module replaced by a folder has no version in the module cache: its
// licence is not read from the folder, the build fails and names it.
func TestAModuleReplacedByAFolderFails(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a program")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.test/prog\n\ngo 1.21\n\nrequire example.test/dep v0.1.0\n\nreplace example.test/dep => ./dep\n")
	writeFile(t, filepath.Join(dir, "main.go"), "package main\n\nimport \"example.test/dep\"\n\nfunc main() { dep.Hello() }\n")
	writeFile(t, filepath.Join(dir, "dep", "go.mod"), "module example.test/dep\n\ngo 1.21\n")
	writeFile(t, filepath.Join(dir, "dep", "dep.go"), "package dep\n\nfunc Hello() {}\n")
	writeFile(t, filepath.Join(dir, "dep", "LICENSE"), mitText)
	program := filepath.Join(dir, "prog")
	cmd := exec.Command("go", "build", "-trimpath", "-o", program, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	goroot, modcache := goEnv(t)
	if _, err := goModules(program, goroot, modcache); err == nil || !strings.Contains(err.Error(), "example.test/dep is replaced by the folder ./dep") {
		t.Fatalf("a module replaced by a folder: %v", err)
	}
}
