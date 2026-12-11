package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/CelikBros/celikdbmanager/release/layout"
	"github.com/CelikBros/celikdbmanager/release/manifest"
)

const (
	// mainPackage is the program's import path, as its build information
	// names it.
	mainPackage = "github.com/CelikBros/celikdbmanager/cmd/celikdbmanager"
	// versionVar is the variable the build stamps with the version.
	versionVar = "github.com/CelikBros/celikdbmanager/internal/product.Version"
)

// stamp is the version the program reports: the release version without
// its leading v.
func stamp(version string) string { return strings.TrimPrefix(version, "v") }

// inspectArchive refuses an archive that is not a release of exactly this
// version, commit and platform: what it holds must pass layout.Read (the
// entries, the program, the licence, the notices, the RELEASE file, the
// screens and on Linux the service units); the program must be built by the
// toolchain running this check, for this platform, without cgo, with trimmed
// paths, without a version-control stamp, and with the version stamped; it
// must embed exactly the archive's screens; and the notices must name every
// module its build information lists.
func inspectArchive(data []byte, m manifest.Manifest) error {
	c, err := layout.Read(bytes.NewReader(data), m)
	if err != nil {
		return err
	}
	f, err := inspectProgram(c.Program, m)
	if err != nil {
		return err
	}
	if err := sameScreens(f, c.ScreenFiles, c.ScreenDirs); err != nil {
		return err
	}
	return noticesCover(c.Program, c.Notices)
}

// inspectProgram checks the program's build information and stamped version,
// and returns it as an ELF file for the checks that read it further.
func inspectProgram(program []byte, m manifest.Manifest) (*elf.File, error) {
	bi, err := buildinfo.Read(bytes.NewReader(program))
	if err != nil {
		return nil, fmt.Errorf("the program carries no Go build information: %w", err)
	}
	if bi.GoVersion != runtime.Version() {
		return nil, fmt.Errorf("the program was built by %q, this check runs on %s; use the release's toolchain", bi.GoVersion, runtime.Version())
	}
	if bi.Path != mainPackage {
		return nil, fmt.Errorf("the program is %q, not %s", bi.Path, mainPackage)
	}
	settings := map[string]string{}
	for _, s := range bi.Settings {
		settings[s.Key] = s.Value
		if strings.HasPrefix(s.Key, "vcs") {
			return nil, fmt.Errorf("the program carries a version-control stamp (%q)", s.Key)
		}
	}
	for key, value := range map[string]string{"GOOS": m.OS, "GOARCH": m.Arch, "CGO_ENABLED": "0", "-trimpath": "true"} {
		if settings[key] != value {
			return nil, fmt.Errorf("the program was built with %s=%q, not %q", key, settings[key], value)
		}
	}
	if m.OS != "linux" {
		return nil, fmt.Errorf("the archive check reads Linux programs only; %s needs its own reader of the version", m.OS)
	}
	f, err := elf.NewFile(bytes.NewReader(program))
	if err != nil {
		return nil, fmt.Errorf("the program is not an ELF file: %w", err)
	}
	machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[m.Arch]
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || machine == 0 || f.Machine != machine {
		return nil, fmt.Errorf("the program is %v %v, not a 64-bit program for %s", f.Class, f.Machine, m.Arch)
	}
	// With -trimpath the build information leaves -ldflags out, so the
	// stamp is read where it took effect: the variable's value in the
	// program, found through the symbol table (the build keeps it, -s is
	// not used; -w drops only the debugging information).
	got, err := elfString(f, versionVar)
	if err != nil {
		return nil, fmt.Errorf("the program's version cannot be read: %w", err)
	}
	if got != stamp(m.Version) {
		return nil, fmt.Errorf("the program's version is %q, not %q", got, stamp(m.Version))
	}
	return f, nil
}

// elfString reads the value of a Go string variable of a 64-bit
// little-endian ELF program: its symbol locates the string header (a data
// pointer and a length, 8 bytes each), and the pointer the bytes.
func elfString(f *elf.File, name string) (string, error) {
	addr, err := elfSymbol(f, name)
	if err != nil {
		return "", err
	}
	header, err := elfRead(f, addr, 16)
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
