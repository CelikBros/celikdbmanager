package mariadb

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The tests in this file hold the rule of signin.go: the password itself
// (in clear, or under a key the server names) is handed to the server only
// on the socket or over TLS with the certificate verified.

const signinSecret = "cdmtest-signin-the-password"

// The nonce of the stand-in's first packet ("abcdefgh" and "ijklmnopqrst").
var standInNonce = []byte("abcdefghijklmnopqrst")

// wire is one connection of a stand-in server, read and written in the
// protocol's packets ("Client/Server Protocol": three bytes of length, one
// of sequence). Everything the client sent, after TLS where there is one, is
// kept in got.
type wire struct {
	c   net.Conn
	seq byte
	got bytes.Buffer
}

func (w *wire) write(payload []byte) {
	head := []byte{byte(len(payload)), byte(len(payload) >> 8), byte(len(payload) >> 16), w.seq}
	w.seq++
	_, _ = w.c.Write(append(head, payload...))
}

// read returns the next packet, or nil when the client sent none before the
// deadline or went.
func (w *wire) read() []byte {
	head := make([]byte, 4)
	if _, err := io.ReadFull(w.c, head); err != nil {
		return nil
	}
	n := int(head[0]) | int(head[1])<<8 | int(head[2])<<16
	body := make([]byte, n)
	if _, err := io.ReadFull(w.c, body); err != nil {
		return nil
	}
	w.got.Write(head)
	w.got.Write(body)
	w.seq = head[3] + 1
	return body
}

// hello writes the server's first packet ("Initial Handshake Packet",
// protocol 10) naming method as the server's default, with TLS offered when
// withTLS.
func (w *wire) hello(method string, withTLS bool) {
	var b bytes.Buffer
	b.WriteByte(10)
	b.WriteString("8.0.40\x00")
	_ = binary.Write(&b, binary.LittleEndian, uint32(7))
	b.WriteString("abcdefgh\x00")
	// CLIENT_LONG_PASSWORD, LONG_FLAG, CONNECT_WITH_DB, PROTOCOL_41,
	// TRANSACTIONS, SECURE_CONNECTION, and CLIENT_SSL when TLS is offered;
	// PLUGIN_AUTH above.
	low := uint16(0xA20D)
	if withTLS {
		low |= 0x0800
	}
	_ = binary.Write(&b, binary.LittleEndian, low)
	b.WriteByte(45)
	_ = binary.Write(&b, binary.LittleEndian, uint16(2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(0x0008))
	b.WriteByte(21)
	b.Write(make([]byte, 10))
	b.WriteString("ijklmnopqrst\x00")
	b.WriteString(method + "\x00")
	w.write(b.Bytes())
}

// denied ends the sign-in with the server's refusal, so that the client goes.
func (w *wire) denied() { w.write([]byte("\xff\x15\x04#28000Access denied")) }

// quiet reports whether the client sends nothing more within a short time.
func (w *wire) quiet() bool {
	_ = w.c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	defer func() { _ = w.c.SetReadDeadline(time.Now().Add(5 * time.Second)) }()
	return w.read() == nil
}

// standInResult is what a stand-in learnt: the password it recovered, if
// any, and every byte the client sent.
type standInResult struct {
	password string
	got      []byte
	// answered says that the client sent its answer to the first packet:
	// its sign-in (the user's name and the method's answer).
	answered bool
}

// signinStandIn starts a server on network ("tcp" or "unix") that, after the
// first packet (naming method) and the client's answer, plays script. A
// non-nil serverTLS is offered and taken when the client asks for it.
func signinStandIn(t *testing.T, network string, serverTLS *tls.Config, method string,
	script func(w *wire, answer []byte) string) (string, func() standInResult) {
	t.Helper()
	address := "127.0.0.1:0"
	if network == "unix" {
		// A socket's path is short (108 bytes on Linux): a folder of the
		// system's own for temporary files, not the test's long one.
		dir, err := os.MkdirTemp("", "cdm")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		address = filepath.Join(dir, "s")
	}
	l, err := net.Listen(network, address)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan standInResult, 1)
	go func() {
		defer l.Close()
		c, err := l.Accept()
		if err != nil {
			done <- standInResult{}
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		w := &wire{c: c}
		w.hello(method, serverTLS != nil)
		answer := w.read()
		if serverTLS != nil && len(answer) == 32 {
			// The SSL request: the rest goes inside TLS.
			tc := tls.Server(c, serverTLS)
			if err := tc.Handshake(); err != nil {
				done <- standInResult{got: w.got.Bytes()}
				return
			}
			_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
			w.c = tc
			answer = w.read()
		}
		if answer == nil {
			done <- standInResult{got: w.got.Bytes()}
			return
		}
		recovered := script(w, answer)
		done <- standInResult{password: recovered, got: w.got.Bytes(), answered: true}
	}()
	return l.Addr().String(), func() standInResult {
		select {
		case r := <-done:
			return r
		case <-time.After(20 * time.Second):
			t.Fatal("the stand-in server never finished")
			return standInResult{}
		}
	}
}

// serverKey is the stand-in's RSA key and its public half as PEM.
func serverKey(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

// decrypt undoes what a client encrypted under key: RSA with OAEP over SHA-1
// of the password and its end byte XORed with the nonce.
func decrypt(key *rsa.PrivateKey, enc []byte) (string, bool) {
	plain, err := rsa.DecryptOAEP(sha1.New(), rand.Reader, key, enc, nil)
	if err != nil {
		return "", false
	}
	for i := range plain {
		plain[i] ^= standInNonce[i%len(standInNonce)]
	}
	return string(bytes.TrimRight(plain, "\x00")), true
}

// switchToSHA256 switches the sign-in to sha256_password ("Authentication
// switch request") and plays the method: the password in clear, or a request
// for the key, answered with the stand-in's own and the answer decrypted.
func switchToSHA256(t *testing.T) func(w *wire, answer []byte) string {
	key, pub := serverKey(t)
	return func(w *wire, _ []byte) string {
		w.write(append(append([]byte("\xfesha256_password\x00"), standInNonce...), 0))
		b := w.read()
		switch {
		case b == nil:
			return ""
		case len(b) == 1 && b[0] == 1:
			w.write(append([]byte{1}, pub...))
			enc := w.read()
			defer w.denied()
			if p, ok := decrypt(key, enc); ok {
				return p
			}
			return ""
		}
		w.denied()
		return string(bytes.TrimRight(b, "\x00"))
	}
}

// scrambleChecks is how the server checks caching_sha2_password's scramble
// ("Caching SHA-2 Pluggable Authentication"): it keeps SHA256(SHA256(password))
// and finds SHA256(password) as XOR(answer, SHA256(kept, nonce)).
func scrambleChecks(answer []byte, password string) bool {
	once := sha256.Sum256([]byte(password))
	kept := sha256.Sum256(once[:])
	h := sha256.New()
	h.Write(kept[:])
	h.Write(standInNonce)
	mask := h.Sum(nil)
	if len(answer) != len(mask) {
		return false
	}
	found := make([]byte, len(mask))
	for i := range mask {
		found[i] = answer[i] ^ mask[i]
	}
	return sha256.Sum256(found) == kept
}

// fullCachingSHA2 answers caching_sha2_password's scramble (named in the
// first packet) with perform_full_authentication and plays the rest: the
// password in clear, or a request for the key (MySQL's 2), answered with the
// stand-in's own.
func fullCachingSHA2(t *testing.T) func(w *wire, answer []byte) string {
	key, pub := serverKey(t)
	return func(w *wire, answer []byte) string {
		if !scrambleChecks(handshakeAuth(answer), signinSecret) {
			t.Error("the scramble of caching_sha2_password is not what the server checks")
		}
		w.write([]byte{1, cachingFullAuth})
		b := w.read()
		switch {
		case b == nil:
			return ""
		case len(b) == 1 && b[0] == 2:
			w.write(append([]byte{1}, pub...))
			enc := w.read()
			defer w.denied()
			if p, ok := decrypt(key, enc); ok {
				return p
			}
			return ""
		}
		w.denied()
		return string(bytes.TrimRight(b, "\x00"))
	}
}

// handshakeAuth takes the authentication answer out of the client's
// Handshake Response packet (protocol 4.1: capabilities, packet size,
// character set, 23 bytes of filler, the user's name ending with a zero byte,
// then the answer with its length before it).
func handshakeAuth(p []byte) []byte {
	if len(p) < 32 {
		return nil
	}
	rest := p[32:]
	i := bytes.IndexByte(rest, 0)
	if i < 0 || i+1 >= len(rest) {
		return nil
	}
	rest = rest[i+1:]
	n := int(rest[0])
	if n >= 0xfb || 1+n > len(rest) {
		return nil
	}
	return rest[1 : 1+n]
}

// selfSigned is a certificate for 127.0.0.1 and a pool that trusts it.
func selfSigned(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "stand-in"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}, pool
}

// signIn signs in to the stand-in at addr as the person's settings say, with
// roots trusted for a verified TLS, and returns the error.
func signIn(t *testing.T, network, addr, choice string, roots *x509.CertPool) error {
	t.Helper()
	values := map[string]string{fieldUser: "u"}
	if network == "unix" {
		values[fieldVia] = viaSocket
		values[fieldSocket] = "/stand-in"
	} else {
		host, port, _ := net.SplitHostPort(addr)
		values[fieldVia], values[fieldHost], values[fieldPort], values[fieldTLS] = viaNetwork, host, port, choice
	}
	st, err := readTarget(engine.Target{Driver: ID, Values: values}, password(signinSecret))
	if err != nil {
		t.Fatal(err)
	}
	// The socket's path is the stand-in's, which on this system need not
	// start with a slash.
	st.address = addr
	if st.tls != nil {
		st.tls.RootCAs = roots
	}
	db, err := newPool(st, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return db.PingContext(ctx)
}

// TestThePasswordIsHandedOverOnlyWhereItIsProtected: on a connection that is
// neither the socket nor TLS with the certificate verified, a stand-in that
// switches the sign-in to sha256_password, or asks caching_sha2_password for
// the full sign-in, receives nothing of the password, in clear or under its
// own key, and the refusal says why. On the socket and over verified TLS the
// same stand-in receives it, as the methods ask: the rule refuses only where
// it must.
func TestThePasswordIsHandedOverOnlyWhereItIsProtected(t *testing.T) {
	serverTLS, roots := selfSigned(t)
	cases := []struct {
		name, network, choice string
		tls                   bool
		method                string
		script                func(*testing.T) func(*wire, []byte) string
		handed                bool
	}{
		{"sha256 without TLS", "tcp", tlsOff, false, "mysql_native_password", switchToSHA256, false},
		{"caching_sha2 without TLS", "tcp", tlsOff, false, "caching_sha2_password", fullCachingSHA2, false},
		{"sha256 over TLS not verified", "tcp", tlsEncrypt, true, "mysql_native_password", switchToSHA256, false},
		{"caching_sha2 over TLS not verified", "tcp", tlsEncrypt, true, "caching_sha2_password", fullCachingSHA2, false},
		{"sha256 over verified TLS", "tcp", tlsVerify, true, "mysql_native_password", switchToSHA256, true},
		{"caching_sha2 over verified TLS", "tcp", tlsVerify, true, "caching_sha2_password", fullCachingSHA2, true},
		{"sha256 through the socket", "unix", "", false, "mysql_native_password", switchToSHA256, true},
		{"caching_sha2 through the socket", "unix", "", false, "caching_sha2_password", fullCachingSHA2, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var offered *tls.Config
			if c.tls {
				offered = serverTLS
			}
			addr, result := signinStandIn(t, c.network, offered, c.method, c.script(t))
			err := signIn(t, c.network, addr, c.choice, roots)
			r := result()
			if err == nil {
				t.Fatal("a sign-in to the stand-in server came back")
			}
			if c.handed {
				if r.password != signinSecret {
					t.Errorf("on a protected connection the stand-in received %q, not the password: the method does not work there", r.password)
				}
				return
			}
			if r.password != "" || bytes.Contains(r.got, []byte(signinSecret)) {
				t.Errorf("the stand-in server recovered the password: %q", r.password)
			}
			var own *engine.Error
			if !errors.As(err, &own) || own != errPasswordExposed {
				t.Errorf("refused with %v; want errPasswordExposed", err)
			}
		})
	}
}

// TestASignInThroughTheDriverIsRefusedBeforeThePasswordLeaves takes the
// stand-in of the review that found it (an authentication switch to
// sha256_password on a connection without TLS, with the stand-in's own key)
// through the driver's Open, and the refusal comes back in the driver's words.
func TestASignInThroughTheDriverIsRefusedBeforeThePasswordLeaves(t *testing.T) {
	addr, result := signinStandIn(t, "tcp", nil, "mysql_native_password", switchToSHA256(t))
	host, port, _ := net.SplitHostPort(addr)
	target := engine.Target{Driver: ID, Values: map[string]string{
		fieldVia: viaNetwork, fieldHost: host, fieldPort: port, fieldTLS: tlsOff, fieldUser: "u",
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := New().Open(ctx, target, password(signinSecret))
	if s != nil {
		_ = s.Close()
	}
	r := result()
	if r.password != "" || bytes.Contains(r.got, []byte(signinSecret)) {
		t.Errorf("the stand-in server recovered the password: %q", r.password)
	}
	if engine.CodeOf(err) != engine.CodeTLS || err.Error() != errPasswordExposed.Error() {
		t.Errorf("refused with %s: %v; want errPasswordExposed", engine.CodeOf(err), err)
	}
}

// TestTheFastPathOfCachingSHA2IsUntouched: without TLS, a server that holds the
// account's verifier answers the scramble with fast_auth_success; the client
// sends nothing more and waits for the server's answer, as the method says.
// The scramble is the one the server checks.
func TestTheFastPathOfCachingSHA2IsUntouched(t *testing.T) {
	waited := false
	addr, result := signinStandIn(t, "tcp", nil, "caching_sha2_password", func(w *wire, answer []byte) string {
		if !scrambleChecks(handshakeAuth(answer), signinSecret) {
			t.Error("the scramble of caching_sha2_password is not what the server checks")
		}
		w.write([]byte{1, cachingFastAuthSuccess})
		waited = w.quiet()
		w.denied()
		return ""
	})
	err := signIn(t, "tcp", addr, tlsOff, nil)
	r := result()
	if !waited {
		t.Error("after fast_auth_success the client sent something")
	}
	if bytes.Contains(r.got, []byte(signinSecret)) {
		t.Error("the password crossed in clear")
	}
	if engine.CodeOf((&session{settings: settings{password: engine.NewSecret(signinSecret)}}).wrap(context.Background(), err)) != engine.CodeSignIn {
		t.Errorf("the server's refusal came back as %v; want the sign-in's", err)
	}
}
