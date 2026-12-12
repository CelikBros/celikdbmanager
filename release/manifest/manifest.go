// Package manifest is the signed description of one release archive: its
// canonical text, the parser that accepts only that text, and the check a
// carrier runs before it installs an archive.
//
// It uses the Go standard library only, so that a carrier can build it as it
// is or port it line by line. The format follows the signed manifest of the
// owner's catalogue, entry C (fixed LF-terminated lines, a raw detached
// Ed25519 signature, immutable names per version), without the sequence
// number and the publication time: nothing here installs updates by itself,
// so nothing keeps a floor; the carrier pins the version it installs.
package manifest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Format is the first line's value. A later, different text gets a new name.
const Format = "celikdbmanager-release-manifest-1"

// Program is the lower-case name every release file starts with.
const Program = "celikdbmanager"

// MaxArchiveSize bounds the archive a manifest may describe (2 GiB).
const MaxArchiveSize = 2 << 30

// MaxManifestSize bounds the manifest file read before it is checked.
const MaxManifestSize = 4096

// keys are the manifest's lines, in their only order.
var keys = []string{"format", "version", "commit", "os", "arch", "archive", "archive_sha256", "archive_size"}

// Manifest is one release archive's identity.
type Manifest struct {
	Version string // canonical SemVer with a leading v, no build metadata
	Commit  string // the 40 lower-case hex digits of the commit built
	OS      string // GOOS of the program inside
	Arch    string // GOARCH of the program inside
	Archive string // the archive's file name, ArchiveName(Version, OS, Arch)
	SHA256  string // 64 lower-case hex digits
	Size    int64  // the archive's size in bytes, 1..MaxArchiveSize
}

var (
	semverRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
	digestRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	wordRe   = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	sizeRe   = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
)

// ValidVersion says whether v is a canonical release version: vMAJOR.MINOR.PATCH
// with an optional pre-release, no build metadata, and no numeric identifier
// with a leading zero (SemVer 2.0.0, items 2 and 9).
func ValidVersion(v string) bool {
	if !semverRe.MatchString(v) {
		return false
	}
	if _, pre, ok := strings.Cut(v, "-"); ok {
		for _, id := range strings.Split(pre, ".") {
			numeric := strings.Trim(id, "0123456789") == ""
			if numeric && len(id) > 1 && id[0] == '0' {
				return false
			}
		}
	}
	return true
}

// ArchiveName is the only file name an archive of this release may have.
func ArchiveName(version, goos, goarch string) string {
	return Program + "-" + version + "-" + goos + "-" + goarch + ".tar.gz"
}

// Check says what is wrong with m, or nil.
func (m Manifest) Check() error {
	switch {
	case !ValidVersion(m.Version):
		return fmt.Errorf("the version %q is not a canonical release version (vMAJOR.MINOR.PATCH[-pre-release])", m.Version)
	case !commitRe.MatchString(m.Commit):
		return errors.New("the commit is not 40 lower-case hex digits")
	case !wordRe.MatchString(m.OS):
		return fmt.Errorf("the operating system %q is not a plain lower-case word", m.OS)
	case !wordRe.MatchString(m.Arch):
		return fmt.Errorf("the architecture %q is not a plain lower-case word", m.Arch)
	case m.Archive != ArchiveName(m.Version, m.OS, m.Arch):
		return fmt.Errorf("the archive is named %q, not %q", m.Archive, ArchiveName(m.Version, m.OS, m.Arch))
	case !digestRe.MatchString(m.SHA256):
		return errors.New("the archive's SHA-256 is not 64 lower-case hex digits")
	case m.Size < 1 || m.Size > MaxArchiveSize:
		return fmt.Errorf("the archive's size %d is outside 1 to %d bytes", m.Size, int64(MaxArchiveSize))
	}
	return nil
}

// Bytes is m's canonical text: the eight lines, each ended by one LF.
func (m Manifest) Bytes() ([]byte, error) {
	if err := m.Check(); err != nil {
		return nil, err
	}
	values := []string{Format, m.Version, m.Commit, m.OS, m.Arch, m.Archive, m.SHA256, strconv.FormatInt(m.Size, 10)}
	var b bytes.Buffer
	for i, k := range keys {
		b.WriteString(k + "=" + values[i] + "\n")
	}
	return b.Bytes(), nil
}

// Parse accepts the canonical text and nothing else: exactly the eight lines
// in order, ASCII, each ended by one LF, no carriage return, no space, no
// empty or extra line, every value in its canonical form.
func Parse(data []byte) (Manifest, error) {
	var m Manifest
	if len(data) > MaxManifestSize {
		return m, fmt.Errorf("the manifest is longer than %d bytes", MaxManifestSize)
	}
	for _, c := range data {
		if c != '\n' && (c < 0x21 || c > 0x7e) {
			return m, errors.New("the manifest holds a byte that is not printable ASCII (a space, a carriage return, a tab or another)")
		}
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return m, errors.New("the manifest does not end with a line feed")
	}
	lines := strings.Split(string(data[:len(data)-1]), "\n")
	if len(lines) != len(keys) {
		return m, fmt.Errorf("the manifest has %d lines, not %d", len(lines), len(keys))
	}
	values := make([]string, len(keys))
	for i, line := range lines {
		k, v, ok := strings.Cut(line, "=")
		if !ok || k != keys[i] {
			return m, fmt.Errorf("line %d is not %s=...", i+1, keys[i])
		}
		values[i] = v
	}
	if values[0] != Format {
		return m, fmt.Errorf("the format is %q, not %q", values[0], Format)
	}
	if !sizeRe.MatchString(values[7]) {
		return m, errors.New("the archive's size is not a canonical decimal number")
	}
	size, err := strconv.ParseInt(values[7], 10, 64)
	if err != nil {
		return m, errors.New("the archive's size is not a canonical decimal number")
	}
	m = Manifest{Version: values[1], Commit: values[2], OS: values[3], Arch: values[4],
		Archive: values[5], SHA256: values[6], Size: size}
	if err := m.Check(); err != nil {
		return Manifest{}, err
	}
	// Belt and braces: the text must be exactly what Bytes writes.
	if canon, _ := m.Bytes(); !bytes.Equal(canon, data) {
		return Manifest{}, errors.New("the manifest is not in its canonical form")
	}
	return m, nil
}

// ParsePublicKey accepts exactly the canonical PEM form of an Ed25519 public
// key ("PUBLIC KEY", PKIX), as EncodePublicKey writes it.
func ParsePublicKey(data []byte) (ed25519.PublicKey, error) {
	if len(data) > 1024 {
		return nil, errors.New("the public key file is longer than a public key")
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" || len(rest) != 0 {
		return nil, errors.New(`the public key file is not one PEM block "PUBLIC KEY" and nothing else`)
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the public key file does not hold a public key")
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("the public key is not an Ed25519 key")
	}
	if canon, _ := EncodePublicKey(pub); !bytes.Equal(canon, data) {
		return nil, errors.New("the public key file is not in its canonical form")
	}
	return pub, nil
}

// EncodePublicKey is the canonical PEM form of pub.
func EncodePublicKey(pub ed25519.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// Expect is what the carrier pinned before it fetched anything. Version, OS
// and Arch are required: with no sequence number in the manifest, the pinned
// version is what keeps an older, validly signed release from being taken
// for the one asked for. Commit is checked when it is set.
type Expect struct {
	Version, OS, Arch, Commit string
}

// Verify is the carrier's check. It returns the manifest when, in this order:
// the public key is canonical Ed25519; the signature is 64 bytes and valid
// for the manifest's exact bytes; the manifest is canonical; its version,
// operating system and architecture (and commit, when pinned) are the ones
// expected; the archive's file name is the manifest's; and the archive has
// the manifest's size and SHA-256. Any other case is an error that says why.
func Verify(manifestData, signature, publicKey []byte, archiveName string, archive io.Reader, want Expect) (Manifest, error) {
	pub, err := ParsePublicKey(publicKey)
	if err != nil {
		return Manifest{}, err
	}
	if len(signature) != ed25519.SignatureSize {
		return Manifest{}, fmt.Errorf("the signature is %d bytes, not %d", len(signature), ed25519.SignatureSize)
	}
	if len(manifestData) > MaxManifestSize {
		return Manifest{}, fmt.Errorf("the manifest is longer than %d bytes", MaxManifestSize)
	}
	if !ed25519.Verify(pub, manifestData, signature) {
		return Manifest{}, errors.New("the signature does not match the manifest and this public key")
	}
	m, err := Parse(manifestData)
	if err != nil {
		return Manifest{}, fmt.Errorf("the manifest is signed but not canonical: %w", err)
	}
	if want.Version == "" || want.OS == "" || want.Arch == "" {
		return Manifest{}, errors.New("the expected version, operating system and architecture are required")
	}
	switch {
	case m.Version != want.Version:
		return Manifest{}, fmt.Errorf("the manifest is for version %s, not %s", m.Version, want.Version)
	case m.OS != want.OS || m.Arch != want.Arch:
		return Manifest{}, fmt.Errorf("the manifest is for %s/%s, not %s/%s", m.OS, m.Arch, want.OS, want.Arch)
	case want.Commit != "" && m.Commit != want.Commit:
		return Manifest{}, fmt.Errorf("the manifest is for commit %s, not %s", m.Commit, want.Commit)
	case archiveName != m.Archive:
		return Manifest{}, fmt.Errorf("the archive file is named %q, the manifest names %q", archiveName, m.Archive)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(archive, m.Size+1))
	if err != nil {
		return Manifest{}, fmt.Errorf("the archive could not be read: %w", err)
	}
	if n != m.Size {
		return Manifest{}, fmt.Errorf("the archive is %s bytes, the manifest says %d", sizeWord(n, m.Size), m.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != m.SHA256 {
		return Manifest{}, fmt.Errorf("the archive's SHA-256 is %s, the manifest says %s", got, m.SHA256)
	}
	return m, nil
}

func sizeWord(n, size int64) string {
	if n > size {
		return "more than " + strconv.FormatInt(size, 10)
	}
	return strconv.FormatInt(n, 10)
}
