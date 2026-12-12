package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/CelikBros/celikdbmanager/release/manifest"
)

// maxKeyFile bounds the private key file read.
const maxKeyFile = 16 << 10

// keygen makes the owner's signing key: the private half in a new file only
// the running account can read (mode 0600 on Unix; on Windows an access list
// of its own for the account and SYSTEM), the public half in a new file that
// is published. It prints the public file's name and SHA-256, nothing else.
func keygen(args []string) error {
	fl := flag.NewFlagSet("keygen", flag.ExitOnError)
	privPath := fl.String("private", "", "the private key file to make; it must not exist")
	pubPath := fl.String("public", "", "the public key file to make; it must not exist")
	_ = fl.Parse(args)
	if fl.NArg() != 0 || *privPath == "" || *pubPath == "" {
		usage()
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	clear(priv)
	if err != nil {
		return err
	}
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	clear(der)
	pubPEM, err := manifest.EncodePublicKey(pub)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(*pubPath); err == nil {
		return fmt.Errorf("%s exists; a key file is never replaced", *pubPath)
	}
	err = createPrivate(*privPath, privPEM)
	clear(privPEM)
	if err != nil {
		return fmt.Errorf("the private key file is not made: %w", err)
	}
	// The new file must pass the same check the signing step makes.
	if err := checkKeyFile(*privPath); err != nil {
		os.Remove(*privPath)
		return fmt.Errorf("the private key file was made but fails its own check, and is removed: %w", err)
	}
	if err := createNew(*pubPath, pubPEM); err != nil {
		os.Remove(*privPath)
		return err
	}
	sum := sha256.Sum256(pubPEM)
	fmt.Printf("made %s (private: keep it off every server and out of the repository)\n", *privPath)
	fmt.Printf("made %s (public), SHA-256 %s\n", *pubPath, hex.EncodeToString(sum[:]))
	return nil
}

// loadPrivateKey reads the signing key after checking its file: a regular
// file, not a link, owned by the running account and readable by no other
// account (checkKeyFile), at most 16 KiB, one PEM block "PRIVATE KEY"
// holding an Ed25519 key in PKCS #8 and nothing else. No error carries any
// of the file's bytes.
func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	if err := checkKeyFile(path); err != nil {
		return nil, fmt.Errorf("the private key file is refused: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("the private key file cannot be opened: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	f.Close()
	defer clear(data)
	if err != nil {
		return nil, errors.New("the private key file cannot be read")
	}
	if len(data) > maxKeyFile {
		return nil, errors.New("the private key file is larger than 16 KiB")
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 || len(block.Headers) != 0 {
		return nil, errors.New(`the private key file is not one unencrypted PEM block "PRIVATE KEY"`)
	}
	defer clear(block.Bytes)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the private key file does not hold a PKCS #8 private key")
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("the private key is not an Ed25519 key")
	}
	return priv, nil
}

// sign checks the manifest and the archive again, builds the release again
// from the manifest's commit and refuses unless the archive and the manifest
// are byte for byte what that build gives (rebuild), signs the manifest's
// exact bytes, and verifies the result with the published public key as a
// carrier would, before it keeps the signature. The private key is read only
// after the comparison.
//
// The comparison is what ties the signed program to the commit: the archive
// check reads what the program says of itself (its build information, its
// stamped version, the files it embeds), which a program built from other
// source says as well. A second archive built apart would only show that two
// builds agree, each of which could have been made from such source; the
// build here is made in this run, on the signer's own computer, from a fresh
// export of the commit, in a folder no other account may enter.
func sign(args []string) error {
	fl := flag.NewFlagSet("sign", flag.ExitOnError)
	keyPath := fl.String("key", "", "the owner's private key file")
	pubPath := fl.String("public-key", "", "the published public key file the private key must belong to")
	_ = fl.Parse(args)
	if fl.NArg() != 2 || *keyPath == "" || *pubPath == "" {
		usage()
	}
	manPath, archivePath := fl.Arg(0), fl.Arg(1)
	sigPath := manPath + ".sig"
	if _, err := os.Lstat(sigPath); err == nil {
		return fmt.Errorf("%s exists; a signature is never replaced", sigPath)
	}

	text, err := os.ReadFile(manPath)
	if err != nil {
		return err
	}
	m, err := manifest.Parse(text)
	if err != nil {
		return fmt.Errorf("the manifest is refused: %w", err)
	}
	if filepath.Base(archivePath) != m.Archive || filepath.Base(manifestPath(archivePath)) != filepath.Base(manPath) {
		return fmt.Errorf("the manifest %s does not belong to the archive %s", manPath, archivePath)
	}
	// The archive is read and inspected again: what is signed is what is
	// in the file now.
	_, again, err := describe(archivePath, m.Version, m.Commit, m.OS, m.Arch)
	if err != nil {
		return fmt.Errorf("the archive is refused: %w", err)
	}
	if !bytes.Equal(again, text) {
		return errors.New("the archive no longer matches its manifest")
	}
	built, done, err := rebuild(m.Version, m.Commit)
	if err != nil {
		return fmt.Errorf("the archive cannot be compared with a build of commit %s: %w", m.Commit, err)
	}
	defer done()
	if err := sameFile(archivePath, filepath.Join(built, m.Archive)); err != nil {
		return fmt.Errorf("the archive is not what a build of commit %s gives: %w", m.Commit, err)
	}
	rebuilt, err := os.ReadFile(filepath.Join(built, filepath.Base(manPath)))
	if err != nil {
		return fmt.Errorf("the build of commit %s wrote no manifest of this archive: %w", m.Commit, err)
	}
	if !bytes.Equal(rebuilt, text) {
		return fmt.Errorf("the manifest is not what a build of commit %s writes", m.Commit)
	}

	pubPEM, err := os.ReadFile(*pubPath)
	if err != nil {
		return err
	}
	pub, err := manifest.ParsePublicKey(pubPEM)
	if err != nil {
		return fmt.Errorf("the public key file is refused: %w", err)
	}
	priv, err := loadPrivateKey(*keyPath)
	if err != nil {
		return err
	}
	defer clear(priv)
	if !bytes.Equal(priv.Public().(ed25519.PublicKey), pub) {
		return errors.New("the private key does not belong to the published public key")
	}
	sig := ed25519.Sign(priv, text)

	archive, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer archive.Close()
	if _, err := manifest.Verify(text, sig, pubPEM, filepath.Base(archivePath), archive,
		manifest.Expect{Version: m.Version, OS: m.OS, Arch: m.Arch, Commit: m.Commit}); err != nil {
		return fmt.Errorf("the new signature does not verify: %w", err)
	}
	if err := createNew(sigPath, sig); err != nil {
		return err
	}
	fmt.Printf("signed %s -> %s\n", manPath, sigPath)
	return nil
}
