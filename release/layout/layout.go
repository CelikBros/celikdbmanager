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
// compressed tar archive; every entry is a folder or a regular file (no link,
// no device, nothing else) under the one top folder, with a plain name that
// appears once; the program (mode 0755), LICENSE, a non-empty
// THIRD-PARTY-NOTICES and the RELEASE file of m are there; screens/ holds
// index.html, only folders of mode 0755 and regular files of mode 0644, each
// inside a folder the archive names before it, and no name that begins with
// a dot (the placeholder the repository keeps in the screens' build folder
// is not part of the screens); and, on Linux, the four service units are
// there, each of mode 0644 with LF line ends.
func Read(r io.Reader, m manifest.Manifest) (*Contents, error) {
	root := Root(m.Version, m.OS, m.Arch)
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("the archive is not gzip-compressed: %w", err)
	}
	tr := tar.NewReader(gz)
	c := &Contents{ScreenFiles: map[string][]byte{}, ScreenDirs: map[string]bool{}}
	seen := map[string]bool{}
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
		if seen[name] {
			return nil, fmt.Errorf("the entry %q appears twice", hdr.Name)
		}
		seen[name] = true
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
		if dir {
			continue
		}
		switch rel {
		case ProgramName(m.OS):
			if hdr.Mode != 0o755 {
				return nil, fmt.Errorf("the program's mode is %o, not 755", hdr.Mode)
			}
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
			if isUnit(rel) {
				if err := takeUnit(rel, hdr, tr); err != nil {
					return nil, err
				}
				units[rel] = true
			}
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

// takeScreen checks one entry under screens/ and keeps it; it returns the
// bytes it read.
func (c *Contents) takeScreen(rel string, dir bool, hdr *tar.Header, r io.Reader) (int64, error) {
	sub := strings.TrimPrefix(strings.TrimPrefix(rel, Screens), "/")
	for _, part := range strings.Split(sub, "/") {
		if strings.HasPrefix(part, ".") {
			return 0, fmt.Errorf("the screens hold %s, a name that begins with a dot", rel)
		}
	}
	if sub != "" {
		parent := path.Dir(sub)
		if parent == "." {
			parent = ""
		}
		if !c.ScreenDirs[parent] {
			return 0, fmt.Errorf("the screens hold %s before (or without) the folder it is in", rel)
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
