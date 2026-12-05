package manifest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"testing"
)

// The acceptance cases of the owner's catalogue, entry C, for the version
// syntax, carried over as they are (its build-metadata case included).
func TestVersions(t *testing.T) {
	for _, v := range []string{"v1.2.3", "v1.2.3-alpha.9", "v1.2.3-alpha.10", "v0.0.0-0", "v0.1.0", "v10.20.30-rc.1.x-y"} {
		if !ValidVersion(v) {
			t.Errorf("%s was refused", v)
		}
	}
	for _, v := range []string{"v01.2.3", "v1.02.3", "v1.2.03", "v1.2.3-01", "v1.2.3-.a", "v1.2.3-a..b",
		"v1.2.3+build", "1.2.3", "v1.2", "v1.2.3-", "V1.2.3", "v1.2.3 ", "v1.2.3-a_b"} {
		if ValidVersion(v) {
			t.Errorf("%s was accepted", v)
		}
	}
}

type fixture struct {
	pub, otherPub []byte
	priv          ed25519.PrivateKey
	archive       []byte
	m             Manifest
	text, sig     []byte
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	// A throwaway key, made here and nowhere else.
	pubKey, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, _, _ := ed25519.GenerateKey(rand.Reader)
	f := fixture{priv: priv, archive: []byte("not really an archive, but bytes with a digest")}
	f.pub, _ = EncodePublicKey(pubKey)
	f.otherPub, _ = EncodePublicKey(otherKey)
	sum := sha256.Sum256(f.archive)
	f.m = Manifest{Version: "v0.1.0", Commit: strings.Repeat("ab", 20), OS: "linux", Arch: "amd64",
		Archive: ArchiveName("v0.1.0", "linux", "amd64"), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(f.archive))}
	if f.text, err = f.m.Bytes(); err != nil {
		t.Fatal(err)
	}
	f.sig = ed25519.Sign(priv, f.text)
	return f
}

var want = Expect{Version: "v0.1.0", OS: "linux", Arch: "amd64"}

func TestTheCanonicalTextIsExactlyEightLines(t *testing.T) {
	f := newFixture(t)
	exp := "format=celikdbmanager-release-manifest-1\n" +
		"version=v0.1.0\n" +
		"commit=" + strings.Repeat("ab", 20) + "\n" +
		"os=linux\n" +
		"arch=amd64\n" +
		"archive=celikdbmanager-v0.1.0-linux-amd64.tar.gz\n" +
		"archive_sha256=" + f.m.SHA256 + "\n" +
		"archive_size=" + "46" + "\n"
	if string(f.text) != exp {
		t.Fatalf("got\n%s\nwant\n%s", f.text, exp)
	}
	if m, err := Parse(f.text); err != nil || m != f.m {
		t.Fatalf("parse: %+v %v", m, err)
	}
}

func TestVerifyAcceptsTheRelease(t *testing.T) {
	f := newFixture(t)
	m, err := Verify(f.text, f.sig, f.pub, f.m.Archive, bytes.NewReader(f.archive), want)
	if err != nil || m != f.m {
		t.Fatalf("%+v %v", m, err)
	}
	pinned := want
	pinned.Commit = f.m.Commit
	if _, err := Verify(f.text, f.sig, f.pub, f.m.Archive, bytes.NewReader(f.archive), pinned); err != nil {
		t.Fatal(err)
	}
}

// Each case changes one thing and must be refused, with the reason named.
func TestVerifyRefuses(t *testing.T) {
	f := newFixture(t)
	resign := func(text []byte) ([]byte, []byte) { return text, ed25519.Sign(f.priv, text) }
	privDER, _ := x509.MarshalPKCS8PrivateKey(f.priv)
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})

	type input struct {
		text, sig, pub []byte
		name           string
		archive        []byte
		want           Expect
	}
	base := func() input {
		return input{text: f.text, sig: f.sig, pub: f.pub, name: f.m.Archive, archive: f.archive, want: want}
	}
	cases := []struct {
		name, reason string
		change       func(*input)
	}{
		{"a wrong version", "not v9.9.9", func(in *input) { in.want.Version = "v9.9.9" }},
		{"a wrong operating system", "not freebsd/amd64", func(in *input) { in.want.OS = "freebsd" }},
		{"a wrong architecture", "not linux/arm64", func(in *input) { in.want.Arch = "arm64" }},
		{"a mismatched pinned commit", "for commit", func(in *input) { in.want.Commit = strings.Repeat("1", 40) }},
		{"no expected version", "required", func(in *input) { in.want.Version = "" }},
		{"another public key", "does not match", func(in *input) { in.pub = f.otherPub }},
		{"a private key given as the public key", "PUBLIC KEY", func(in *input) { in.pub = privPEM }},
		{"a public key with an extra line", "nothing else", func(in *input) { in.pub = append(append([]byte{}, f.pub...), '\n') }},
		{"a public key with headers", "canonical", func(in *input) {
			block, _ := pem.Decode(f.pub)
			block.Headers = map[string]string{"Comment": "x"}
			in.pub = pem.EncodeToMemory(block)
		}},
		{"a signature cut short", "not 64", func(in *input) { in.sig = f.sig[:63] }},
		{"a signature of other bytes", "does not match", func(in *input) { in.sig = ed25519.Sign(f.priv, []byte("x")) }},
		{"tampered signed bytes", "does not match", func(in *input) { in.text = append(append([]byte{}, f.text...), 'x') }},
		{"validly signed text with an extra line feed", "not canonical", func(in *input) {
			in.text, in.sig = resign(append(append([]byte{}, f.text...), '\n'))
		}},
		{"validly signed text with carriage returns", "not canonical", func(in *input) {
			in.text, in.sig = resign(bytes.ReplaceAll(f.text, []byte("\n"), []byte("\r\n")))
		}},
		{"validly signed text with lines in another order", "not canonical", func(in *input) {
			lines := strings.SplitAfter(string(f.text), "\n")
			lines[3], lines[4] = lines[4], lines[3]
			in.text, in.sig = resign([]byte(strings.Join(lines, "")))
		}},
		{"validly signed text with another format name", "not canonical", func(in *input) {
			in.text, in.sig = resign(bytes.Replace(f.text, []byte("manifest-1"), []byte("manifest-2"), 1))
		}},
		{"validly signed text with a size written with a leading zero", "not canonical", func(in *input) {
			in.text, in.sig = resign(bytes.Replace(f.text, []byte("archive_size="), []byte("archive_size=0"), 1))
		}},
		{"validly signed text with an archive name of another release", "not canonical", func(in *input) {
			in.text, in.sig = resign(bytes.Replace(f.text, []byte("archive=celikdbmanager-v0.1.0"), []byte("archive=celikdbmanager-v0.0.9"), 1))
		}},
		{"validly signed text with a sequence line", "not canonical", func(in *input) {
			in.text, in.sig = resign(bytes.Replace(f.text, []byte("version="), []byte("sequence=1\nversion="), 1))
		}},
		{"an archive under another name", "named", func(in *input) { in.name = "celikdbmanager.tar.gz" }},
		{"a changed archive", "SHA-256", func(in *input) {
			in.archive = append([]byte{}, f.archive...)
			in.archive[0] ^= 1
		}},
		{"a longer archive", "more than", func(in *input) { in.archive = append(append([]byte{}, f.archive...), 0) }},
		{"a shorter archive", "45 bytes", func(in *input) { in.archive = f.archive[:len(f.archive)-1] }},
	}
	for _, c := range cases {
		in := base()
		c.change(&in)
		_, err := Verify(in.text, in.sig, in.pub, in.name, bytes.NewReader(in.archive), in.want)
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: the reason %q does not say %q", c.name, err, c.reason)
		}
	}
}

func TestBytesRefusesWhatParseRefuses(t *testing.T) {
	f := newFixture(t)
	bad := f.m
	bad.Size = MaxArchiveSize + 1
	if _, err := bad.Bytes(); err == nil {
		t.Fatal("an archive over 2 GiB was described")
	}
	bad = f.m
	bad.Commit = strings.ToUpper(bad.Commit)
	if _, err := bad.Bytes(); err == nil {
		t.Fatal("an upper-case commit was described")
	}
	bad = f.m
	bad.Archive = "x.tar.gz"
	if _, err := bad.Bytes(); err == nil {
		t.Fatal("another archive name was described")
	}
}
