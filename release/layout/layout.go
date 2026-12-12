// Package layout is the check of what a release archive holds: one top
// folder; in it the program, the licence, the third-party notices, the
// RELEASE file, the screens and, on Linux, the service units; each entry a
// folder or a regular file of the mode the release gives it.
//
// It uses the Go standard library only, so that a carrier can build it as it
// is or port it line by line. release-tool runs it before it writes or signs
// a manifest (and then checks the program itself, which needs the release's
// toolchain); release-verify runs it after the signature and the checksum
// have passed.
package layout

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/CelikBros/celikdbmanager/release/manifest"
)

const (
	// Licence is the file of the terms the program is used under.
	Licence = "LICENSE"
	// Notices is the file of the licences of the code of others the program
	// links and the screens bundle (release-tool notices writes it).
	Notices = "THIRD-PARTY-NOTICES"
	// Screens is the folder of the screens, the same files the program
	// embeds, for a door that serves them itself.
	Screens = "screens"
	// ScreensIndex is the screens' first page; a release without it has no
	// screens.
	ScreensIndex = Screens + "/index.html"

	// maxProgram bounds the program read from an archive (256 MiB).
	maxProgram = 256 << 20
	// maxScreens bounds the screens' files together (64 MiB).
	maxScreens = 64 << 20
	// maxNotices bounds the notices file (16 MiB).
	maxNotices = 16 << 20
	// maxUnit bounds a unit file.
	maxUnit = 64 << 10
	// maxScreenPart bounds each part of a name under screens/, and
	// maxScreenName the name under screens/ as a whole (in characters, which
	// screenName makes bytes). Windows bounds a path to MAX_PATH, 260
	// characters, unless long paths are turned on ("Maximum Path Length
	// Limitation", the Win32 documentation); the screens are put under a
	// folder the person chooses and the archive's top folder, so their own
	// names are kept far below it. The screens' build writes names of about
	// 25 characters.
	maxScreenPart = 64
	maxScreenName = 128
)

// LinuxUnits are the service units a Linux archive carries under its top
// folder, from release/systemd: the stand-alone mode's service, and the panel
// mode's service with its two socket units (release/RELEASE.md, "The service
// units").
var LinuxUnits = []string{
	"systemd/celikdbmanager.service",
	"systemd/celikdbmanager-panel.service",
	"systemd/celikdbmanager-panel-http.socket",
	"systemd/celikdbmanager-panel-control.socket",
}

// Root is the archive's top folder.
func Root(version, goos, goarch string) string {
	return strings.TrimSuffix(manifest.ArchiveName(version, goos, goarch), ".tar.gz")
}

// ProgramName is the program's file name in the archive.
func ProgramName(goos string) string {
	if goos == "windows" {
		return manifest.Program + ".exe"
	}
	return manifest.Program
}

// ReleaseFile is the archive's RELEASE member: what the archive is, readable
// without starting the program.
func ReleaseFile(version, commit, goos, goarch string) string {
	return "version=" + version + "\ncommit=" + commit + "\nos=" + goos + "\narch=" + goarch + "\n"
}

// Contents is what a checked archive holds, for the checks that read the
// program.
type Contents struct {
	Program []byte
	Notices []byte
	// ScreenFiles maps each file's path under screens/ to its content;
	// ScreenDirs holds each folder's path under screens/ ("" is the screens
	// folder itself).
	ScreenFiles map[string][]byte
	ScreenDirs  map[string]bool
}

// Read reads a release archive of m and refuses it unless: it is a gzip
// compressed tar archive; every entry is one the release names (below), of
// the kind and the exact mode it gives it, inside a folder the archive names
// before it, under the one top folder (mode 0755), with a plain name that
// appears once, also when case is ignored, and whose every part ends in
// neither a dot nor a space and holds neither ':' nor '\' (on Windows each of
// those is another spelling of another name, or names a stream of a file);
// the program (mode 0755), LICENSE, a non-empty THIRD-PARTY-NOTICES and the
// RELEASE file of m (each mode 0644) are there; screens/ holds index.html,
// only folders of mode 0755 and regular files of mode 0644, and only names
// screenName takes (so none that begins with a dot: the placeholder the
// repository keeps in the screens' build folder is not part of the screens);
// and, on Linux, the folder
// systemd/ (mode 0755) holds the four service units, each of mode 0644 with
// LF line ends, and nothing else. Nothing else is taken: no other file or
// folder, whatever its mode.
func Read(r io.Reader, m manifest.Manifest) (*Contents, error) {
	root := Root(m.Version, m.OS, m.Arch)
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("the archive is not gzip-compressed: %w", err)
	}
	tr := tar.NewReader(gz)
	c := &Contents{ScreenFiles: map[string][]byte{}, ScreenDirs: map[string]bool{}}
	seen := map[string]bool{}
	folded := map[string]string{}
	dirs := map[string]bool{}
	var release []byte
	licence, notices := false, false
	screensSize := int64(0)
	units := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the archive is not a tar archive: %w", err)
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		if name != root && !strings.HasPrefix(name, root+"/") {
			return nil, fmt.Errorf("the entry %q is outside the top folder %s", hdr.Name, root)
		}
		if path.Clean(name) != name || strings.Contains(name, "..") {
			return nil, fmt.Errorf("the entry %q is not a plain path", hdr.Name)
		}
		if err := plainParts(name); err != nil {
			return nil, fmt.Errorf("the entry %q %v", hdr.Name, err)
		}
		if seen[name] {
			return nil, fmt.Errorf("the entry %q appears twice", hdr.Name)
		}
		seen[name] = true
		if other, ok := folded[foldCase(name)]; ok {
			return nil, fmt.Errorf("the entries %q and %q differ only in case", other, hdr.Name)
		}
		folded[foldCase(name)] = hdr.Name
		// archive/tar's Reader gives the type of each entry in Typeflag
		// (a link, a device, a FIFO each have their own); only a folder
		// and a regular file are taken.
		dir := false
		switch hdr.Typeflag {
		case tar.TypeDir:
			dir = true
		case tar.TypeReg:
		default:
			return nil, fmt.Errorf("the entry %q is neither a folder nor a regular file", hdr.Name)
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(name, root), "/")
		if rel != "" {
			parent := path.Dir(rel)
			if parent == "." {
				parent = ""
			}
			if !dirs[parent] {
				return nil, fmt.Errorf("the archive holds %q before (or without) the folder it is in", name)
			}
		}
		if dir {
			dirs[rel] = true
		}
		if rel == Screens || strings.HasPrefix(rel, Screens+"/") {
			n, err := c.takeScreen(rel, dir, hdr, tr)
			if err != nil {
				return nil, err
			}
			if screensSize += n; screensSize > maxScreens {
				return nil, errors.New("the screens are larger than 64 MiB")
			}
			continue
		}
		want, named := named(rel, dir, m.OS)
		if !named {
			kind := "file"
			if dir {
				kind = "folder"
			}
			return nil, fmt.Errorf("the archive holds the %s %q, which the release does not name", kind, name)
		}
		if hdr.Mode != want {
			return nil, fmt.Errorf("the archive's %s has mode %o, not %o", name, hdr.Mode, want)
		}
		if dir {
			continue
		}
		switch rel {
		case ProgramName(m.OS):
			if hdr.Size > maxProgram {
				return nil, errors.New("the program is larger than 256 MiB")
			}
			if c.Program, err = io.ReadAll(tr); err != nil {
				return nil, err
			}
		case "RELEASE":
			if release, err = io.ReadAll(io.LimitReader(tr, 4096)); err != nil {
				return nil, err
			}
		case Licence:
			licence = true
		case Notices:
			if hdr.Size > maxNotices {
				return nil, fmt.Errorf("the archive's %s is larger than 16 MiB", Notices)
			}
			if c.Notices, err = io.ReadAll(io.LimitReader(tr, maxNotices)); err != nil {
				return nil, err
			}
			notices = len(c.Notices) > 0
		default:
			if err := takeUnit(rel, hdr, tr); err != nil {
				return nil, err
			}
			units[rel] = true
		}
	}
	if lack := missingUnits(units, m.OS); len(lack) > 0 {
		return nil, fmt.Errorf("the archive holds no %s/%s", root, strings.Join(lack, ", "))
	}
	switch {
	case c.Program == nil:
		return nil, fmt.Errorf("the archive holds no %s/%s", root, ProgramName(m.OS))
	case !licence:
		return nil, fmt.Errorf("the archive holds no %s/%s", root, Licence)
	case !notices:
		return nil, fmt.Errorf("the archive holds no %s/%s, or an empty one", root, Notices)
	case c.ScreenFiles["index.html"] == nil:
		return nil, fmt.Errorf("the archive holds no %s/%s", root, ScreensIndex)
	case string(release) != ReleaseFile(m.Version, m.Commit, m.OS, m.Arch):
		return nil, fmt.Errorf("the archive's RELEASE file does not say %s, %s, %s/%s", m.Version, m.Commit, m.OS, m.Arch)
	}
	return c, nil
}

// named says whether the release names rel, an entry under the top folder
// outside screens/, as a folder (dir) or a file, and the mode it gives it:
// the top folder and the program 0755; LICENSE, the notices and RELEASE
// 0644; on Linux the folder systemd 0755 and the units 0644.
func named(rel string, dir bool, goos string) (mode int64, ok bool) {
	switch {
	case dir && rel == "":
		return 0o755, true
	case dir && rel == "systemd" && goos == "linux":
		return 0o755, true
	case dir:
		return 0, false
	case rel == ProgramName(goos):
		return 0o755, true
	case rel == Licence || rel == Notices || rel == "RELEASE":
		return 0o644, true
	case goos == "linux" && isUnit(rel):
		return 0o644, true
	}
	return 0, false
}

// plainParts refuses a name one of whose parts ends in a dot or a space, or
// holds ':' or '\'. Windows drops a trailing dot or space from a name (so
// "celikdbmanager.exe." is the program's own file), reads "name:stream" as a
// stream of the file name, and '\' as a folder's separator ("Naming Files,
// Paths, and Namespaces", the Win32 documentation).
func plainParts(name string) error {
	for _, part := range strings.Split(name, "/") {
		switch {
		case strings.HasSuffix(part, ".") || strings.HasSuffix(part, " "):
			return fmt.Errorf("has a part, %q, that ends in a dot or a space", part)
		case strings.ContainsAny(part, `:\`):
			return fmt.Errorf("has a part, %q, that holds ':' or '\\'", part)
		}
	}
	return nil
}

// foldCase is name with each letter replaced by the smallest of the letters
// it equals when case is ignored (Unicode's simple case folding, as
// strings.EqualFold compares): two names that a file system which ignores
// case takes for one have the same foldCase.
func foldCase(name string) string {
	var b strings.Builder
	for _, r := range name {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		b.WriteRune(least)
	}
	return b.String()
}

// takeScreen checks one entry under screens/ and keeps it; it returns the
// bytes it read.
func (c *Contents) takeScreen(rel string, dir bool, hdr *tar.Header, r io.Reader) (int64, error) {
	sub := strings.TrimPrefix(strings.TrimPrefix(rel, Screens), "/")
	if sub != "" {
		if err := screenName(sub); err != nil {
			return 0, fmt.Errorf("the screens hold %q, %v", rel, err)
		}
	}
	if dir {
		if hdr.Mode != 0o755 {
			return 0, fmt.Errorf("the screens' folder %s has mode %o, not 755", rel, hdr.Mode)
		}
		c.ScreenDirs[sub] = true
		return 0, nil
	}
	if hdr.Mode != 0o644 {
		return 0, fmt.Errorf("the screens' file %s has mode %o, not 644", rel, hdr.Mode)
	}
	if hdr.Size < 0 || hdr.Size > maxScreens {
		return 0, fmt.Errorf("the screens' file %s is larger than 64 MiB", rel)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxScreens))
	if err != nil {
		return 0, err
	}
	c.ScreenFiles[sub] = data
	return int64(len(data)), nil
}

// screenName refuses a name under screens/ (sub, without "screens/") longer
// than maxScreenName, or one of whose parts is longer than maxScreenPart, or
// holds anything but ASCII letters, digits, '.', '-' and '_', or begins with
// anything but a letter or a digit, or is a device name of Windows. The
// screens' build names its files so ("assets/index-B9TfwtoZ.js": the
// bundler's hashes use '-' and '_').
//
// It is a list of what is taken, not of what is refused, because a
// file system reads more names as one than a list of refusals keeps up
// with: on a volume with short names "INDEX~1.HTM" is another spelling of a
// longer name; "NUL" and "CON" name devices; '*', '?', '<', '>', '|', '"'
// and control characters are not taken in a name on Windows; and a name
// composed and the same name decomposed are one on some file systems and two
// on others ("Naming Files, Paths, and Namespaces", the Win32
// documentation). A part that ends in a dot is refused for every name
// (plainParts).
func screenName(sub string) error {
	if len(sub) > maxScreenName {
		return fmt.Errorf("a name longer than %d characters", maxScreenName)
	}
	for _, part := range strings.Split(sub, "/") {
		if len(part) > maxScreenPart {
			return fmt.Errorf("a name with a part longer than %d characters", maxScreenPart)
		}
		for _, r := range part {
			if r >= 0x80 || !isAlnum(byte(r)) && r != '.' && r != '-' && r != '_' {
				return fmt.Errorf("a name with %+q (%U) in it; a name there holds only ASCII letters, digits, '.', '-' and '_'", r, r)
			}
		}
		switch {
		case part == "":
			return errors.New("a name with an empty part")
		case part[0] == '.':
			return errors.New("a name that begins with a dot")
		case !isAlnum(part[0]):
			return errors.New("a name that begins with neither a letter nor a digit")
		}
		if isDevice(part) {
			return fmt.Errorf("a name, %q, that Windows keeps for a device", part)
		}
	}
	return nil
}

func isAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// isDevice says whether part, of ASCII only, is a name Windows keeps for a
// device, in any case, alone or with an extension ("NUL.txt" and
// "NUL.tar.gz" are "NUL" too): CON, PRN, AUX, NUL, COM0 to COM9, LPT0 to
// LPT9 ("Naming Files, Paths, and Namespaces", the Win32 documentation; its
// COM and LPT with a superscript digit are not ASCII, so screenName refuses
// them before).
func isDevice(part string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(part), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	return len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) &&
		'0' <= base[3] && base[3] <= '9'
}

// isUnit says whether rel, a name under the top folder, is one of LinuxUnits.
func isUnit(rel string) bool {
	for _, u := range LinuxUnits {
		if rel == u {
			return true
		}
	}
	return false
}

// takeUnit checks one unit's entry: a regular file of mode 0644, of text with
// LF line ends only (systemd.syntax(7) reads a line to its newline; a carriage
// return would be part of a value).
func takeUnit(rel string, hdr *tar.Header, r io.Reader) error {
	if hdr.Mode != 0o644 {
		return fmt.Errorf("the unit %s has mode %o, not 644", rel, hdr.Mode)
	}
	if hdr.Size <= 0 || hdr.Size > maxUnit {
		return fmt.Errorf("the unit %s is empty or larger than 64 KiB", rel)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxUnit))
	if err != nil {
		return err
	}
	if bytes.IndexByte(data, '\r') >= 0 {
		return fmt.Errorf("the unit %s has carriage returns", rel)
	}
	return nil
}

// missingUnits says which units a Linux archive lacks, none for another
// system.
func missingUnits(have map[string]bool, goos string) []string {
	if goos != "linux" {
		return nil
	}
	var out []string
	for _, name := range LinuxUnits {
		if !have[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
