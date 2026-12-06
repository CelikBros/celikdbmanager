package main

import (
	"bufio"
	"bytes"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The kinds of work a notice is about, as the notices file writes them.
const (
	kindModule  = "Go module"
	kindPackage = "Screen package"
)

// notice is one work of others in the program or its screens.
type notice struct {
	kind, name, version string
	replacedBy          string // "PATH VERSION" of a module's replacement
	licence             string // the recognised licence's identifier
	file                string // the licence file's name in the work
	text                []byte // the licence file, LF line ends
	source              string // where the source of exactly this version is (MPL-2.0)
}

// noticesCmd writes the third-party notices of a built program and of the
// screens it embeds (release/build.sh runs it for every target):
//
//	release-tool notices -program P -goroot G -modcache M -web W -bundle B -o OUT
func noticesCmd(args []string) error {
	fl := flag.NewFlagSet("notices", flag.ExitOnError)
	program := fl.String("program", "", "the built program")
	goroot := fl.String("goroot", "", "the toolchain that built it (go env GOROOT)")
	modcache := fl.String("modcache", "", "the module cache it was built from (go env GOMODCACHE)")
	web := fl.String("web", "", "the screens' folder, with the packages the build installed")
	bundle := fl.String("bundle", "", "the bundler's account of the modules it bundled")
	out := fl.String("o", "", "the notices file to write; it must not exist")
	_ = fl.Parse(args)
	if fl.NArg() != 0 || *program == "" || *goroot == "" || *modcache == "" || *web == "" || *bundle == "" || *out == "" {
		usage()
	}
	text, err := makeNotices(*program, *goroot, *modcache, *web, *bundle)
	if err != nil {
		return err
	}
	return createNew(*out, text)
}

func makeNotices(program, goroot, modcache, web, bundle string) ([]byte, error) {
	mods, err := goModules(program, goroot, modcache)
	if err != nil {
		return nil, err
	}
	pkgs, err := screenPackages(web, bundle)
	if err != nil {
		return nil, err
	}
	return renderNotices(mods, pkgs), nil
}

// goModules are the modules whose code is linked into the program: the
// standard library of the toolchain that built it, and every module its
// build information lists. The build information is read from the program
// itself; its Deps are "all the dependency modules, both direct and
// indirect, that contributed packages to the build of this binary" (go doc
// runtime/debug.BuildInfo), each with its version, its checksum and its
// replacement (go doc runtime/debug.Module). Each module's licence is read
// in the module cache, in the folder of exactly that version, where the
// build read its code: GOMODCACHE/<escaped path>@<escaped version>
// (GOROOT/src/cmd/go/internal/modfetch/cache.go, DownloadDir), every
// upper-case letter of the path and the version written as "!" and the
// letter in lower case (the module package the toolchain carries under
// GOROOT/src/cmd/vendor, module.go, "Escaped Paths").
func goModules(program, goroot, modcache string) ([]notice, error) {
	bi, err := buildinfo.ReadFile(program)
	if err != nil {
		return nil, fmt.Errorf("the program's build information cannot be read: %w", err)
	}
	std, err := standardLibrary(goroot, bi.GoVersion)
	if err != nil {
		return nil, err
	}
	out := []notice{std}
	for _, d := range bi.Deps {
		n := notice{kind: kindModule, name: d.Path, version: d.Version}
		from := d
		if d.Replace != nil {
			// A replacement without a module version is a folder ("If the
			// @v in new@v is omitted, the new path should be a local module
			// root directory": go help mod edit, -replace); the build
			// information gives it the version "(devel)".
			if !moduleVersion.MatchString(d.Replace.Version) {
				return nil, fmt.Errorf("the module %s is replaced by the folder %s; its licence is not read from a folder", d.Path, d.Replace.Path)
			}
			from = d.Replace
			n.replacedBy = from.Path + " " + from.Version
		}
		if !moduleVersion.MatchString(from.Version) || from.Path == "" {
			return nil, fmt.Errorf("the module %s has the version %q, not a published one", d.Path, from.Version)
		}
		dir := filepath.Join(modcache, filepath.FromSlash(escapeModule(from.Path))+"@"+escapeModule(from.Version))
		if err := n.readLicence(dir, "the module "+from.Path+" "+from.Version); err != nil {
			return nil, err
		}
		if n.licence == idMPL2 {
			n.source = fmt.Sprintf("the module %s at %s, content checksum %s (go mod download %s@%s)",
				from.Path, from.Version, from.Sum, from.Path, from.Version)
		}
		out = append(out, n)
	}
	return out, nil
}

// moduleVersion is a module version as the build information writes it (a
// semantic version with its leading v, pseudo-versions included).
var moduleVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.+-]+)?$`)

// standardLibrary is the notice of the toolchain's standard library, which
// every Go program links: its module name from GOROOT/src/go.mod, its
// version from GOROOT/VERSION (whose first line must be the version that
// built the program), its licence from GOROOT.
func standardLibrary(goroot, goVersion string) (notice, error) {
	version, err := firstLine(filepath.Join(goroot, "VERSION"))
	if err != nil {
		return notice{}, fmt.Errorf("the toolchain's version cannot be read: %w", err)
	}
	if version != goVersion {
		return notice{}, fmt.Errorf("the toolchain at the given GOROOT is %s, the program was built by %s", version, goVersion)
	}
	modFile, err := os.ReadFile(filepath.Join(goroot, "src", "go.mod"))
	if err != nil {
		return notice{}, err
	}
	name := ""
	for _, line := range strings.Split(string(modFile), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			name = f[1]
			break
		}
	}
	if name == "" {
		return notice{}, errors.New("the toolchain's src/go.mod names no module")
	}
	n := notice{kind: kindModule, name: name, version: goVersion}
	return n, n.readLicence(goroot, "the standard library "+goVersion)
}

func firstLine(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	if !s.Scan() {
		return "", fmt.Errorf("%s is empty", p)
	}
	return strings.TrimSpace(s.Text()), nil
}

func escapeModule(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// licenceFile is the name of a licence file at the top of a module or a
// package: LICENSE, LICENCE or COPYING, in any case, alone or followed by a
// suffix (LICENSE.md, LICENSE-MIT, COPYING.txt).
var licenceFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying)([._-][^/]*)?$`)

// readLicence finds the licence file at the top of dir and recognises it.
// No candidate, or candidates whose texts differ, fail: which one applies is
// not guessed.
func (n *notice) readLicence(dir, what string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("%s: its folder cannot be read: %w", what, err)
	}
	var names []string
	var texts [][]byte
	for _, e := range entries {
		if !e.Type().IsRegular() || !licenceFile.MatchString(e.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		names, texts = append(names, e.Name()), append(texts, lfText(data))
	}
	if len(names) == 0 {
		return fmt.Errorf("%s has no licence file", what)
	}
	for _, t := range texts[1:] {
		if !bytes.Equal(t, texts[0]) {
			return fmt.Errorf("%s has licence files that differ (%s); which one applies cannot be told", what, strings.Join(names, ", "))
		}
	}
	id, err := recognise(texts[0])
	if err != nil {
		return fmt.Errorf("%s: its licence file %s is not recognised: %v", what, names[0], err)
	}
	n.licence, n.file, n.text = id, names[0], texts[0]
	return nil
}

// lfText is a text with LF line ends only, ended by one.
func lfText(data []byte) []byte {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	data = bytes.ReplaceAll(data, []byte("\r"), []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	return data
}

// bundleAccount is what the screens' build writes of the bundle
// (web/build/bundleAccount.ts): the id of every module the bundler put into
// an output chunk, a path relative to the screens' folder with "/"
// separators, or, for a module the bundler or a plugin made with no file
// behind it, the bundler's mark for such a module (a leading NUL byte)
// followed by its id.
type bundleAccount struct {
	Modules []string `json:"modules"`
}

// screenPackages are the installed packages whose code the bundle holds,
// learnt from the bundler's own account of the modules it put into the
// output: a module in a folder node_modules/NAME (or node_modules/@SCOPE/NAME,
// the last such folder in its path) belongs to that package; a module the
// bundler made itself whose id begins with a package's name (its runtime
// helper, "\0NAME/...") belongs to that installed package; a module of the
// screens' own folder is ours and needs no notice. Anything else fails: a
// module outside the screens' folder, or a made module whose name is no
// installed package. A package only the build runs (the bundler, a plugin,
// the type checker) puts no module into a chunk and is not listed.
func screenPackages(web, accountPath string) ([]notice, error) {
	data, err := os.ReadFile(accountPath)
	if err != nil {
		return nil, fmt.Errorf("the bundler's account cannot be read: %w", err)
	}
	var acc bundleAccount
	if err := json.Unmarshal(data, &acc); err != nil {
		return nil, fmt.Errorf("the bundler's account is not what the screens' build writes: %w", err)
	}
	if len(acc.Modules) == 0 {
		return nil, errors.New("the bundler's account names no module")
	}
	dirs := map[string]bool{}
	for _, id := range acc.Modules {
		dir, err := packageDir(id)
		if err != nil {
			return nil, err
		}
		if dir != "" {
			dirs[dir] = true
		}
	}
	var lock *packageLock
	byName := map[string]notice{}
	for _, dir := range keys(dirs) {
		n, err := screenPackage(web, dir)
		if err != nil {
			return nil, err
		}
		if n.licence == idMPL2 {
			if lock == nil {
				if lock, err = readLock(web); err != nil {
					return nil, fmt.Errorf("the package %s %s is under MPL-2.0, and the lockfile that would say where its source is cannot be read: %w", n.name, n.version, err)
				}
			}
			e, ok := lock.Packages[dir]
			if !ok || e.Resolved == "" || e.Integrity == "" || e.Version != n.version {
				return nil, fmt.Errorf("the package %s %s is under MPL-2.0, and the lockfile does not say where its source is", n.name, n.version)
			}
			n.source = fmt.Sprintf("the package archive %s, integrity %s", e.Resolved, e.Integrity)
		}
		key := n.name + " " + n.version
		if _, ok := byName[key]; !ok {
			byName[key] = n
		}
	}
	out := make([]notice, 0, len(byName))
	for _, k := range keys(byName) {
		out = append(out, byName[k])
	}
	return out, nil
}

// packageDir is the folder, relative to the screens' folder, of the package
// a bundled module belongs to; "" for a module of the screens' own.
func packageDir(id string) (string, error) {
	made := strings.HasPrefix(id, "\x00")
	p, _, _ := strings.Cut(strings.TrimPrefix(id, "\x00"), "?")
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, ":") || path.Clean(p) != p {
		return "", fmt.Errorf("the bundle holds the module %q, which is not a plain path in the screens' folder", id)
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == ".." {
			return "", fmt.Errorf("the bundle holds the module %q, outside the screens' folder", id)
		}
	}
	last := -1
	for i, s := range segs {
		if s == "node_modules" {
			last = i
		}
	}
	var prefix string
	var rest []string
	switch {
	case last >= 0:
		prefix, rest = strings.Join(segs[:last+1], "/")+"/", segs[last+1:]
	case made:
		prefix, rest = "node_modules/", segs
	default:
		return "", nil
	}
	// A package's name is one folder, or two for a scoped one (@SCOPE/NAME);
	// a module of it is a path below that.
	n := 1
	if len(rest) > 0 && strings.HasPrefix(rest[0], "@") {
		n = 2
	}
	if len(rest) < n+1 {
		return "", fmt.Errorf("the bundle holds the module %q, which names no package", id)
	}
	return prefix + strings.Join(rest[:n], "/"), nil
}

// screenPackage reads an installed package's name, version and licence.
func screenPackage(web, dir string) (notice, error) {
	var pj struct {
		Name    string          `json:"name"`
		Version string          `json:"version"`
		License json.RawMessage `json:"license"`
	}
	full := filepath.Join(web, filepath.FromSlash(dir))
	data, err := os.ReadFile(filepath.Join(full, "package.json"))
	if err != nil {
		return notice{}, fmt.Errorf("the bundle holds code of %s, which is no installed package: %w", dir, err)
	}
	if err := json.Unmarshal(data, &pj); err != nil {
		return notice{}, fmt.Errorf("the package at %s has an unreadable package.json: %w", dir, err)
	}
	if pj.Name == "" || pj.Version == "" || !strings.HasSuffix(dir, "node_modules/"+pj.Name) {
		return notice{}, fmt.Errorf("the package at %s names itself %q %q", dir, pj.Name, pj.Version)
	}
	n := notice{kind: kindPackage, name: pj.Name, version: pj.Version}
	if err := n.readLicence(full, "the package "+pj.Name+" "+pj.Version); err != nil {
		return notice{}, err
	}
	// What the package declares must be what its licence file says.
	if len(pj.License) > 0 {
		var declared string
		if err := json.Unmarshal(pj.License, &declared); err != nil || declared != n.licence {
			return notice{}, fmt.Errorf("the package %s %s declares the licence %s, its licence file %s is %s", pj.Name, pj.Version, pj.License, n.file, n.licence)
		}
	}
	return n, nil
}

type packageLock struct {
	Packages map[string]struct {
		Version   string `json:"version"`
		Resolved  string `json:"resolved"`
		Integrity string `json:"integrity"`
	} `json:"packages"`
}

func readLock(web string) (*packageLock, error) {
	data, err := os.ReadFile(filepath.Join(web, "package-lock.json"))
	if err != nil {
		return nil, err
	}
	var l packageLock
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("the lockfile cannot be read: %w", err)
	}
	return &l, nil
}

const rule = "================================================================================\n"

// renderNotices writes the notices: a head, then the Go modules and the
// screen packages, each list in byte order of the names (then versions),
// each entry's identity and its licence's full text; LF line ends, no time
// and no path of the building computer.
func renderNotices(mods, pkgs []notice) []byte {
	var b bytes.Buffer
	b.WriteString("THIRD-PARTY NOTICES\n\n" +
		"The program in this archive and its screens contain the work of others, each\n" +
		"under its own licence: the Go modules linked into the program and the packages\n" +
		"bundled into its screens. For each, this file gives its name, its version, its\n" +
		"licence and the full text of its licence file as that version ships it. The\n" +
		"program as a whole is under the licence in LICENSE.\n\n" +
		"The release build writes this file from the program's own build information and\n" +
		"from the bundler's account of the modules it bundled.\n")
	section := func(title string, list []notice) {
		sorted := append([]notice{}, list...)
		sort.Slice(sorted, func(i, j int) bool {
			if sorted[i].name != sorted[j].name {
				return sorted[i].name < sorted[j].name
			}
			return sorted[i].version < sorted[j].version
		})
		b.WriteString("\n" + rule + title + "\n" + rule)
		for _, n := range sorted {
			b.WriteString("\n" + n.kind + ": " + n.name + "\n")
			b.WriteString("Version: " + n.version + "\n")
			if n.replacedBy != "" {
				b.WriteString("Replaced by: " + n.replacedBy + "\n")
			}
			b.WriteString("Licence: " + n.licence + "\n")
			b.WriteString("Licence file: " + n.file + "\n")
			if n.source != "" {
				b.WriteString("Source of this version: " + n.source + "\n")
			}
			b.WriteString("\n")
			b.Write(n.text)
		}
	}
	section(fmt.Sprintf("Go modules linked into the program (%d)", len(mods)), mods)
	section(fmt.Sprintf("Packages bundled into the screens (%d)", len(pkgs)), pkgs)
	return b.Bytes()
}

// noticesCover refuses notices that do not name every module the program's
// build information lists, at the version linked.
func noticesCover(program, notices []byte) error {
	bi, err := buildinfo.Read(bytes.NewReader(program))
	if err != nil {
		return err
	}
	text := string(notices)
	for _, d := range bi.Deps {
		if !strings.Contains(text, "\n"+kindModule+": "+d.Path+"\nVersion: "+d.Version+"\n") {
			return fmt.Errorf("the archive's %s does not name the module %s %s the program links", "THIRD-PARTY-NOTICES", d.Path, d.Version)
		}
	}
	return nil
}
