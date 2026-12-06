package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/CelikBros/celikdbmanager/release/manifest"
)

const (
	// mainPackage is the program's import path, as its build information
	// names it.
	mainPackage = "github.com/CelikBros/celikdbmanager/cmd/celikdbmanager"
	// versionVar is the variable the build stamps with the version.
	versionVar = "github.com/CelikBros/celikdbmanager/internal/product.Version"
	// maxProgram bounds the program read from an archive (256 MiB).
	maxProgram = 256 << 20
)

// rootName is the archive's top folder.
func rootName(version, goos, goarch string) string {
	return strings.TrimSuffix(manifest.ArchiveName(version, goos, goarch), ".tar.gz")
}

// programName is the program's file name in the archive.
func programName(goos string) string {
	if goos == "windows" {
		return manifest.Program + ".exe"
	}
	return manifest.Program
}

// releaseFile is the archive's RELEASE member: what the archive is, readable
// without starting the program.
func releaseFile(version, commit, goos, goarch string) string {
	return "version=" + version + "\ncommit=" + commit + "\nos=" + goos + "\narch=" + goarch + "\n"
}

// stamp is the version the program reports: the release version without
// its leading v.
func stamp(version string) string { return strings.TrimPrefix(version, "v") }

// inspectArchive refuses an archive that is not a release of exactly this
// version, commit and platform: every entry a folder or a regular file under
// the one top folder, no name twice, no "..", the program, the licence and
// the RELEASE file present, and on Linux the service units (units.go); the
// program built by the toolchain running this
// check, for this platform, without cgo, with trimmed paths, without a
// version-control stamp, and with the version stamped.
func inspectArchive(data []byte, m manifest.Manifest) error {
	root := rootName(m.Version, m.OS, m.Arch)
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("the archive is not gzip-compressed: %w", err)
	}
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	var program, release []byte
	licence := false
	units := unitCheck{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("the archive is not a tar archive: %w", err)
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		if name != root && !strings.HasPrefix(name, root+"/") {
			return fmt.Errorf("the entry %q is outside the top folder %s", hdr.Name, root)
		}
		if path.Clean(name) != name || strings.Contains(name, "..") {
			return fmt.Errorf("the entry %q is not a plain path", hdr.Name)
		}
		if seen[name] {
			return fmt.Errorf("the entry %q appears twice", hdr.Name)
		}
		seen[name] = true
		switch hdr.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		default:
			return fmt.Errorf("the entry %q is neither a folder nor a regular file", hdr.Name)
		}
		switch strings.TrimPrefix(name, root+"/") {
		case programName(m.OS):
			if hdr.Mode != 0o755 {
				return fmt.Errorf("the program's mode is %o, not 755", hdr.Mode)
			}
			if hdr.Size > maxProgram {
				return errors.New("the program is larger than 256 MiB")
			}
			if program, err = io.ReadAll(tr); err != nil {
				return err
			}
		case "RELEASE":
			if release, err = io.ReadAll(io.LimitReader(tr, 4096)); err != nil {
				return err
			}
		case "LICENSE":
			licence = true
		default:
			if rel := strings.TrimPrefix(name, root+"/"); isUnit(rel) {
				if err := units.take(rel, hdr, tr); err != nil {
					return err
				}
			}
		}
	}
	if lack := units.missing(m.OS); len(lack) > 0 {
		return fmt.Errorf("the archive holds no %s/%s", root, strings.Join(lack, ", "))
	}
	switch {
	case program == nil:
		return fmt.Errorf("the archive holds no %s/%s", root, programName(m.OS))
	case !licence:
		return fmt.Errorf("the archive holds no %s/LICENSE", root)
	case string(release) != releaseFile(m.Version, m.Commit, m.OS, m.Arch):
		return fmt.Errorf("the archive's RELEASE file does not say %s, %s, %s/%s", m.Version, m.Commit, m.OS, m.Arch)
	}
	return inspectProgram(program, m)
}

func inspectProgram(program []byte, m manifest.Manifest) error {
	bi, err := buildinfo.Read(bytes.NewReader(program))
	if err != nil {
		return fmt.Errorf("the program carries no Go build information: %w", err)
	}
	if bi.GoVersion != runtime.Version() {
		return fmt.Errorf("the program was built by %s, this check runs on %s; use the release's toolchain", bi.GoVersion, runtime.Version())
	}
	if bi.Path != mainPackage {
		return fmt.Errorf("the program is %s, not %s", bi.Path, mainPackage)
	}
	settings := map[string]string{}
	for _, s := range bi.Settings {
		settings[s.Key] = s.Value
		if strings.HasPrefix(s.Key, "vcs") {
			return fmt.Errorf("the program carries a version-control stamp (%s)", s.Key)
		}
	}
	for key, value := range map[string]string{"GOOS": m.OS, "GOARCH": m.Arch, "CGO_ENABLED": "0", "-trimpath": "true"} {
		if settings[key] != value {
			return fmt.Errorf("the program was built with %s=%q, not %q", key, settings[key], value)
		}
	}
	if m.OS != "linux" {
		return fmt.Errorf("the archive check reads Linux programs only; %s needs its own reader of the version", m.OS)
	}
	f, err := elf.NewFile(bytes.NewReader(program))
	if err != nil {
		return fmt.Errorf("the program is not an ELF file: %w", err)
	}
	machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[m.Arch]
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || machine == 0 || f.Machine != machine {
		return fmt.Errorf("the program is %v %v, not a 64-bit program for %s", f.Class, f.Machine, m.Arch)
	}
	// With -trimpath the build information leaves -ldflags out, so the
	// stamp is read where it took effect: the variable's value in the
	// program, found through the symbol table (the build keeps it, -s is
	// not used; -w drops only the debugging information).
	got, err := elfString(f, versionVar)
	if err != nil {
		return fmt.Errorf("the program's version cannot be read: %w", err)
	}
	if got != stamp(m.Version) {
		return fmt.Errorf("the program's version is %q, not %q", got, stamp(m.Version))
	}
	return nil
}

// elfString reads the value of a Go string variable of a 64-bit
// little-endian ELF program: its symbol locates the string header (a data
// pointer and a length, 8 bytes each), and the pointer the bytes.
func elfString(f *elf.File, name string) (string, error) {
	syms, err := f.Symbols()
	if err != nil {
		return "", fmt.Errorf("no symbol table: %w", err)
	}
	for _, s := range syms {
		if s.Name != name {
			continue
		}
		header, err := elfRead(f, s.Value, 16)
		if err != nil {
			return "", err
		}
		ptr, n := binary.LittleEndian.Uint64(header[:8]), binary.LittleEndian.Uint64(header[8:])
		if n > 256 {
			return "", fmt.Errorf("the string is %d bytes long", n)
		}
		data, err := elfRead(f, ptr, n)
		return string(data), err
	}
	return "", fmt.Errorf("no symbol %s", name)
}

// elfRead reads n bytes at a virtual address from the section that holds it.
func elfRead(f *elf.File, addr, n uint64) ([]byte, error) {
	for _, sec := range f.Sections {
		if sec.Type != elf.SHT_PROGBITS || addr < sec.Addr || addr+n > sec.Addr+sec.Size {
			continue
		}
		buf := make([]byte, n)
		if _, err := sec.ReadAt(buf, int64(addr-sec.Addr)); err != nil {
			return nil, err
		}
		return buf, nil
	}
	return nil, fmt.Errorf("no section holds the address %#x", addr)
}

// describe makes the manifest of an archive file after inspecting it.
func describe(archivePath, version, commit, goos, goarch string) (manifest.Manifest, []byte, error) {
	data, err := os.ReadFile(archivePath)
	if err != nil {
		return manifest.Manifest{}, nil, err
	}
	sum := sha256.Sum256(data)
	m := manifest.Manifest{Version: version, Commit: commit, OS: goos, Arch: goarch,
		Archive: filepath.Base(archivePath), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	text, err := m.Bytes()
	if err != nil {
		return manifest.Manifest{}, nil, err
	}
	if err := inspectArchive(data, m); err != nil {
		return manifest.Manifest{}, nil, err
	}
	return m, text, nil
}

// manifestPath is where the manifest of an archive is written.
func manifestPath(archivePath string) string {
	return strings.TrimSuffix(archivePath, ".tar.gz") + ".manifest"
}

// writeManifest inspects the archive and writes beside it its manifest and
// its checksum line (the format sha256sum -c reads).
func writeManifest(args []string) error {
	fl := flag.NewFlagSet("manifest", flag.ExitOnError)
	version := fl.String("version", "", "the release version")
	commit := fl.String("commit", "", "the commit built")
	goos := fl.String("os", "", "the target operating system")
	goarch := fl.String("arch", "", "the target architecture")
	_ = fl.Parse(args)
	if fl.NArg() != 1 {
		usage()
	}
	archivePath := fl.Arg(0)
	m, text, err := describe(archivePath, *version, *commit, *goos, *goarch)
	if err != nil {
		return err
	}
	if err := createNew(manifestPath(archivePath), text); err != nil {
		return err
	}
	return createNew(archivePath+".sha256", []byte(m.SHA256+"  "+m.Archive+"\n"))
}
