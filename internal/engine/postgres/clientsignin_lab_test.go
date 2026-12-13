package postgres

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// clearTextStandIn is a server that answers TLS with a certificate of its own
// (which no authority the client knows signed) and asks for the password in
// clear text (AuthenticationCleartextPassword). It returns its address, its
// certificate as PEM, and what the client sent it after the TLS handshake.
func clearTextStandIn(t *testing.T) (string, string, func() []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	got := make(chan []byte, 1)
	go func() {
		defer l.Close()
		raw, err := l.Accept()
		if err != nil {
			got <- nil
			return
		}
		defer raw.Close()
		_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
		var c net.Conn = raw
		message := func() []byte {
			var n uint32
			if binary.Read(c, binary.BigEndian, &n) != nil || n < 4 || n > 1<<16 {
				return nil
			}
			b := make([]byte, n-4)
			_, _ = io.ReadFull(c, b)
			return b
		}
		first := message()
		if len(first) != 4 || binary.BigEndian.Uint32(first) != 80877103 {
			got <- nil
			return
		}
		_, _ = c.Write([]byte("S"))
		tc := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
		if tc.Handshake() != nil {
			got <- nil
			return
		}
		c = tc
		if message() == nil {
			got <- nil
			return
		}
		_, _ = c.Write([]byte{'R', 0, 0, 0, 8, 0, 0, 0, 3})
		var all bytes.Buffer
		_, _ = io.Copy(&all, c)
		got <- all.Bytes()
	}()
	return l.Addr().String(), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), func() []byte {
		select {
		case b := <-got:
			return b
		case <-time.After(20 * time.Second):
			t.Fatal("the stand-in server never finished")
			return nil
		}
	}
}

// TestTheClientProgramVerifiesTheCertificateBeforeThePassword: the person
// chose a verified TLS, and the client programs of export and import (psql,
// pg_dump), started with the session's own connection (connection), meet a
// server whose certificate no authority signed and that asks for the
// password in clear text: libpq refuses the certificate in the handshake
// ("SSL Support": verify-full "verif[ies] that the server certificate is
// signed by a trusted CA" before anything of the sign-in), so the stand-in
// receives nothing. The control: the same connection told that the
// stand-in's certificate is its authority hands the password over, so the
// stand-in can read it when it is sent.
func TestTheClientProgramVerifiesTheCertificateBeforeThePassword(t *testing.T) {
	lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	const secret = "cdmtest-fixes1-the-password"
	for _, program := range []string{programLoad, programDump} {
		for _, trusted := range []bool{false, true} {
			name := program + " untrusted"
			if trusted {
				name = program + " trusted (control)"
			}
			t.Run(name, func(t *testing.T) {
				addr, authority, result := clearTextStandIn(t)
				host, port, _ := net.SplitHostPort(addr)
				st, err := readTarget(engine.Target{Driver: ID, Values: map[string]string{
					fieldVia: viaNetwork, fieldHost: host, fieldPort: port, fieldTLS: tlsVerify, fieldUser: "u", fieldDatabase: "d",
				}}, password(secret))
				if err != nil {
					t.Fatal(err)
				}
				env, file, err := (&session{settings: st}).connection("d")
				if err != nil {
					t.Fatal(err)
				}
				files := []engine.CommandFile{file}
				if trusted {
					for i, e := range env {
						if e.Name == "PGSSLROOTCERT" {
							env[i] = engine.EnvVar{Name: "PGSSLROOTCERT", File: "ca"}
						}
					}
					files = append(files, engine.CommandFile{Name: "ca", Content: engine.NewSecret(authority)})
				}
				args := []engine.Arg{{Text: "--no-psqlrc"}, {Text: "--command=SELECT 1"}}
				if program == programDump {
					args = []engine.Arg{{Text: "--schema-only"}}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				var said []string
				err = labRunner(t.TempDir()).Run(ctx, engine.Command{Program: program, Args: args, Env: env,
					Files: files, Output: engine.StreamLog, Version: versionCheck(program, []int{leastSignIn})},
					nil, nil, func(l string) { said = append(said, l) })
				got := result()
				if err == nil {
					t.Error("the client signed in to the stand-in")
				}
				if strings.Contains(strings.Join(said, "\n"), secret) {
					t.Error("the client program wrote the password")
				}
				switch {
				case trusted && !bytes.Contains(got, []byte(secret)):
					t.Fatalf("with its certificate trusted the stand-in did not get the password: the test proves nothing (the client said %q)", said)
				case !trusted && got != nil:
					t.Errorf("the client went on past an untrusted certificate and sent %d bytes (password among them: %v; it said %q)",
						len(got), bytes.Contains(got, []byte(secret)), said)
				}
			})
		}
	}
}
