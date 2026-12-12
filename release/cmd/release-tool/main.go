// Command release-tool makes the files of a release: the archive, its
// checksum and manifest, the owner's signing key, and the signature.
//
//	release-tool pack -mtime UNIX-SECONDS -exec NAME[,NAME...] -o ARCHIVE.tar.gz DIR
//	release-tool manifest -version V -commit C -os OS -arch ARCH ARCHIVE.tar.gz
//	release-tool notices -program P -goroot G -modcache M -web W -bundle B -o OUT
//	release-tool keygen -private PRIVATE.pem -public PUBLIC.pem
//	release-tool sign -key PRIVATE.pem -public-key PUBLIC.pem MANIFEST ARCHIVE.tar.gz
//
// release/build.sh runs notices, pack and manifest; the owner runs keygen
// once and sign for every release (release/RELEASE.md), in a clone checked
// out at the release's commit: sign runs release/build.sh there again and
// signs only an archive byte for byte the same as the one it built. No
// command takes a key's content as an argument or prints it, and no command
// replaces a file that exists.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "pack":
		err = pack(os.Args[2:])
	case "manifest":
		err = writeManifest(os.Args[2:])
	case "notices":
		err = noticesCmd(os.Args[2:])
	case "keygen":
		err = keygen(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "release-tool %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  release-tool pack -mtime UNIX-SECONDS -exec NAME[,NAME...] -o ARCHIVE.tar.gz DIR
  release-tool manifest -version V -commit C -os OS -arch ARCH ARCHIVE.tar.gz
  release-tool notices -program P -goroot G -modcache M -web W -bundle B -o OUT
  release-tool keygen -private PRIVATE.pem -public PUBLIC.pem
  release-tool sign -key PRIVATE.pem -public-key PUBLIC.pem MANIFEST ARCHIVE.tar.gz`)
	os.Exit(2)
}

// createNew makes a file that must not exist yet, readable by everybody
// (archives, checksums, manifests and signatures are published).
func createNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("%s is not made, a release file is never replaced: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}
