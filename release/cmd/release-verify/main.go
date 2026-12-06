// Command release-verify is the check a carrier runs before it installs a
// release archive. It uses the Go standard library only.
//
//	release-verify -public-key KEY.pem -manifest M -signature M.sig -archive A.tar.gz \
//	    -version v0.1.0 -os linux -arch amd64 [-commit 40-HEX]
//
// It prints one line, "yes: ..." with the release's identity and exits 0, or
// "no: ..." with the reason and exits 1. A usage error exits 2. The rules are
// those of manifest.Verify, and then, on the archive that passed them, those
// of layout.Read: what a release archive holds.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/CelikBros/celikdbmanager/release/layout"
	"github.com/CelikBros/celikdbmanager/release/manifest"
)

func main() {
	var (
		pubPath  = flag.String("public-key", "", "the release public key (PEM), as published by the owner")
		manPath  = flag.String("manifest", "", "the release manifest")
		sigPath  = flag.String("signature", "", "the manifest's detached signature (64 bytes)")
		archPath = flag.String("archive", "", "the release archive")
		version  = flag.String("version", "", "the version you pinned, for example v0.1.0 (required)")
		goos     = flag.String("os", "", "the operating system you install on, for example linux (required)")
		goarch   = flag.String("arch", "", "the architecture you install on, for example amd64 (required)")
		commit   = flag.String("commit", "", "the commit you pinned (optional)")
	)
	flag.Parse()
	if flag.NArg() != 0 || *pubPath == "" || *manPath == "" || *sigPath == "" || *archPath == "" ||
		*version == "" || *goos == "" || *goarch == "" {
		fmt.Fprintln(os.Stderr, "usage: release-verify -public-key F -manifest F -signature F -archive F -version V -os OS -arch ARCH [-commit C]")
		os.Exit(2)
	}
	m, err := verify(*pubPath, *manPath, *sigPath, *archPath,
		manifest.Expect{Version: *version, OS: *goos, Arch: *goarch, Commit: *commit})
	if err != nil {
		fmt.Println("no:", err)
		os.Exit(1)
	}
	fmt.Printf("yes: %s %s for %s/%s, commit %s, archive %s, %d bytes, SHA-256 %s\n",
		manifest.Program, m.Version, m.OS, m.Arch, m.Commit, m.Archive, m.Size, m.SHA256)
}

func verify(pubPath, manPath, sigPath, archPath string, want manifest.Expect) (manifest.Manifest, error) {
	pub, err := readSmall(pubPath, 1024, "the public key")
	if err != nil {
		return manifest.Manifest{}, err
	}
	text, err := readSmall(manPath, manifest.MaxManifestSize, "the manifest")
	if err != nil {
		return manifest.Manifest{}, err
	}
	sig, err := readSmall(sigPath, 64, "the signature")
	if err != nil {
		return manifest.Manifest{}, err
	}
	f, err := openRegular(archPath, "the archive")
	if err != nil {
		return manifest.Manifest{}, err
	}
	defer f.Close()
	m, err := manifest.Verify(text, sig, pub, filepath.Base(archPath), f, want)
	if err != nil {
		return manifest.Manifest{}, err
	}
	// The archive is signed and whole; what it holds is read from the start
	// again, from the same open file.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return manifest.Manifest{}, fmt.Errorf("the archive could not be read again: %w", err)
	}
	if _, err := layout.Read(io.LimitReader(f, m.Size), m); err != nil {
		return manifest.Manifest{}, fmt.Errorf("the archive is signed but does not hold a release: %w", err)
	}
	return m, nil
}

// openRegular opens a regular file, never a device, a pipe or a directory.
func openRegular(path, what string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s could not be opened: %w", what, err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s is not a regular file", what)
	}
	return f, nil
}

// readSmall reads a regular file of at most limit bytes.
func readSmall(path string, limit int64, what string) ([]byte, error) {
	f, err := openRegular(path, what)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s could not be read: %w", what, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is longer than %d bytes", what, limit)
	}
	return data, nil
}
