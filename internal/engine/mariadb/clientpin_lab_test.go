package mariadb

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The tests of this file hold the client programs, under TLS verified, to the
// certificate the session's own verification accepted (clientpin.go).

// pinKey is a key and the certificate made for it.
type pinKey struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
	der  []byte
}

func pinNewKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var pinSerial struct {
	sync.Mutex
	n int64
}

func pinNextSerial() *big.Int {
	pinSerial.Lock()
	defer pinSerial.Unlock()
	pinSerial.n++
	return big.NewInt(time.Now().UnixNano() + pinSerial.n)
}

// pinAuthorityOf is an authority of the test's own, trusted by nothing but
// what a test hands it to.
func pinAuthorityOf(t *testing.T, name string) pinKey {
	t.Helper()
	k := pinNewKey(t)
	tmpl := &x509.Certificate{SerialNumber: pinNextSerial(), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return pinKey{k, c, der}
}

func (a pinKey) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(a.cert)
	return p
}

func (a pinKey) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.der})
}

// pinLeaf is what a server's certificate says.
type pinLeaf struct {
	dns                 []string
	ips                 []net.IP
	cn                  string
	notBefore, notAfter time.Time
	eku                 []x509.ExtKeyUsage
}

// pinIssue makes a server certificate for l, signed by parent, or by its own
// key when parent is nil, and the TLS of a server that presents it.
func pinIssue(t *testing.T, parent *pinKey, l pinLeaf) (*tls.Config, pinKey) {
	t.Helper()
	k := pinNewKey(t)
	if l.notBefore.IsZero() {
		l.notBefore = time.Now().Add(-48 * time.Hour)
	}
	if l.notAfter.IsZero() {
		l.notAfter = time.Now().Add(48 * time.Hour)
	}
	if l.eku == nil {
		l.eku = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
	tmpl := &x509.Certificate{SerialNumber: pinNextSerial(), Subject: pkix.Name{CommonName: l.cn},
		NotBefore: l.notBefore, NotAfter: l.notAfter, DNSNames: l.dns, IPAddresses: l.ips,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: l.eku, BasicConstraintsValid: true}
	signer, signerKey := tmpl, k
	if parent != nil {
		signer, signerKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signer, &k.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	chain := [][]byte{der}
	if parent != nil {
		chain = append(chain, parent.der)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: chain, PrivateKey: k}}, MinVersion: tls.VersionTLS12}, pinKey{k, c, der}
}

// forbiddenPort is a port of the second lab machine no test may touch.
const forbiddenPort = 55418

// pinListen listens on a free TCP port of host, never forbiddenPort.
func pinListen(t *testing.T, host string) net.Listener {
	t.Helper()
	for range 20 {
		l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			t.Fatalf("listen on %s: %v", host, err)
		}
		if l.Addr().(*net.TCPAddr).Port != forbiddenPort {
			return l
		}
		_ = l.Close()
	}
	t.Fatal("no free port")
	return nil
}

// pinStandIn is a stand-in server on host that presents serverTLS (none when
// nil) to every connection, and counts the connections and the sign-ins: a
// sign-in is any packet the client sends after its request for TLS (or, with
// no TLS, its first answer), the packet that names the user.
type pinStandIn struct {
	addr string
	mu   sync.Mutex
	conn int
	sign int
	tls  []string
}

func startPinStandIn(t *testing.T, host string, serverTLS *tls.Config) *pinStandIn {
	t.Helper()
	l := pinListen(t, host)
	s := &pinStandIn{addr: l.Addr().String()}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = l.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				s.serve(c, serverTLS)
			}()
		}
	}()
	return s
}

func (s *pinStandIn) serve(c net.Conn, serverTLS *tls.Config) {
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	s.mu.Lock()
	s.conn++
	s.mu.Unlock()
	w := &wire{c: c}
	w.hello("mysql_native_password", serverTLS != nil)
	answer := w.read()
	if serverTLS != nil && len(answer) == 32 {
		tc := tls.Server(c, serverTLS)
		if err := tc.Handshake(); err != nil {
			s.mu.Lock()
			s.tls = append(s.tls, err.Error())
			s.mu.Unlock()
			return
		}
		_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
		w.c = tc
		answer = w.read()
	}
	if answer == nil {
		return
	}
	s.mu.Lock()
	s.sign++
	s.mu.Unlock()
	w.denied()
}

// counts are the connections the stand-in took and the sign-ins it got.
func (s *pinStandIn) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn, s.sign
}

// pinHosts are the hosts the tests enter: a name, the IPv4 and IPv6 loopback
// addresses, and an address of the machine's own on another network, when it
// has one.
func pinHosts(t *testing.T) []string {
	t.Helper()
	hosts := []string{"localhost", "127.0.0.1", "::1"}
	if a := ownAddress(t); a != "" {
		hosts = append(hosts, a)
	} else {
		t.Log("this machine has no IPv4 address but its loopback")
	}
	return hosts
}

// ownAddress is the first IPv4 address of the machine that is not a loopback
// address, "" when it has none.
func ownAddress(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			return n.IP.String()
		}
	}
	return ""
}

// pinNames are the names a good certificate holds for hosts.
func pinNames(hosts []string) pinLeaf {
	var l pinLeaf
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			l.ips = append(l.ips, ip)
		} else {
			l.dns = append(l.dns, h)
		}
	}
	return l
}

// pinSettings are the session's settings for host and the stand-in's port,
// under TLS verified, trusting roots alone.
func pinSettings(t *testing.T, host, addr string, roots *x509.CertPool) settings {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	st, err := readTarget(engine.Target{Driver: ID, Values: map[string]string{fieldUser: "u", fieldVia: viaNetwork,
		fieldHost: host, fieldPort: port, fieldTLS: tlsVerify}}, password(signinSecret))
	if err != nil {
		t.Fatal(err)
	}
	st.tls.RootCAs = roots
	return st
}

// sessionLeaf connects as serverFingerprint does, through the session's
// checked connector with pinTLS, and answers the fingerprint pinTLS took (""
// for none) and the connection's error. On a stand-in the sign-in is refused,
// so the connection fails either way; what counts is the certificate taken.
func sessionLeaf(ctx context.Context, t *testing.T, st settings) (string, error) {
	t.Helper()
	if fp, err := (&session{settings: st}).serverFingerprint(ctx); err == nil {
		return fp, nil
	}
	tc, taken := st.pinTLS()
	cfg := st.config()
	cfg.TLS = tc
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := checked{Connector: connector, network: st.network, protected: st.protected(), refuse: st.refuse, listed: st.listed}.Connect(ctx)
	if err == nil {
		_ = conn.Close()
	}
	return taken(), (&session{settings: st}).wrap(ctx, err)
}

// runPinnedClient runs program with the command's connection for st held to
// fingerprint, as a job would: after the version check. It answers what the
// client said, its error, and the version check's refusal, if it refused.
func runPinnedClient(t *testing.T, program string, st settings, fingerprint string) ([]string, error, *transfer.OldError) {
	t.Helper()
	args, file, err := st.clientArgs(fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if program == programLoad {
		args = append(args, engine.Arg{Text: "--batch"}, engine.Arg{Text: "--execute=SELECT 1"})
	} else {
		args = append(args, engine.Arg{Text: "--"}, engine.Arg{Text: "d"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	runner := transfer.LocalRunner{Dir: t.TempDir()}
	cmd := engine.Command{Program: program, Args: args, Files: []engine.CommandFile{file}, Output: engine.StreamLog,
		Version: st.clientCheck(program)}
	var old *transfer.OldError
	if err := transfer.CheckClient(ctx, runner, cmd); errors.As(err, &old) {
		return nil, nil, old
	} else if err != nil {
		t.Fatal(err)
	}
	var said []string
	var mu sync.Mutex
	err = runner.Run(ctx, cmd, nil, &bytes.Buffer{}, func(l string) {
		mu.Lock()
		said = append(said, l)
		mu.Unlock()
	})
	return said, err, nil
}

// TestTheClientSignsInOnlyToTheCertificateTheSessionVerified: under TLS
// verified, for each host the person may enter (a name, 127.0.0.1, ::1 and an
// address of the machine on another network) and for each certificate the
// session's verification refuses (one no authority signed, one an unknown
// authority signed, one a trusted authority signed for another name, for
// another address, with the name only in the subject's common name, expired,
// not yet valid, for clients only), the session takes no certificate and
// signs in nowhere, and both client programs, held to the certificate the
// session verified for that host, send the stand-in no sign-in. Controls: the
// session takes the good certificate (the one the clients are held to) and
// signs in; held to it, each client signs in to the stand-in that presents
// it; held to another, it does not; to a stand-in without TLS it does not.
// Where the machine's client programs are older than 11.4.2, the version
// check refuses them under TLS verified with words that say why, and they are
// not run.
func TestTheClientSignsInOnlyToTheCertificateTheSessionVerified(t *testing.T) {
	lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	ca := pinAuthorityOf(t, "cdmtest pin authority")
	stranger := pinAuthorityOf(t, "cdmtest unknown authority")
	hosts := pinHosts(t)
	names := pinNames(hosts)
	goodTLS, good := pinIssue(t, &ca, names)
	now := time.Now()
	type kind struct {
		name string
		leaf func(host string) (*tls.Config, pinKey)
	}
	kinds := []kind{
		{"no authority", func(string) (*tls.Config, pinKey) { return pinIssue(t, nil, names) }},
		{"unknown authority", func(string) (*tls.Config, pinKey) { return pinIssue(t, &stranger, names) }},
		{"another name", func(string) (*tls.Config, pinKey) { return pinIssue(t, &ca, pinLeaf{dns: []string{"other.invalid"}}) }},
		{"another address", func(string) (*tls.Config, pinKey) {
			return pinIssue(t, &ca, pinLeaf{ips: []net.IP{net.ParseIP("10.9.8.7")}})
		}},
		{"common name only", func(host string) (*tls.Config, pinKey) { return pinIssue(t, &ca, pinLeaf{cn: host}) }},
		{"expired", func(string) (*tls.Config, pinKey) {
			l := names
			l.notBefore, l.notAfter = now.Add(-72*time.Hour), now.Add(-time.Hour)
			return pinIssue(t, &ca, l)
		}},
		{"not yet valid", func(string) (*tls.Config, pinKey) {
			l := names
			l.notBefore, l.notAfter = now.Add(time.Hour), now.Add(72*time.Hour)
			return pinIssue(t, &ca, l)
		}},
		{"for clients only", func(string) (*tls.Config, pinKey) {
			l := names
			l.eku = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
			return pinIssue(t, &ca, l)
		}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	listenHost := func(host string) string {
		if host == "localhost" {
			return "127.0.0.1"
		}
		return host
	}
	for _, host := range hosts {
		t.Run(host, func(t *testing.T) {
			// The session: the good certificate is taken, and its
			// fingerprint is the one the clients are held to.
			sv := startPinStandIn(t, listenHost(host), goodTLS)
			st := pinSettings(t, host, sv.addr, ca.pool())
			fp, err := sessionLeaf(ctx, t, st)
			if fp != fingerprintOf(good.der) {
				t.Fatalf("the session did not take the good certificate for %s: %v", host, err)
			}
			if _, signed := sv.counts(); signed == 0 {
				t.Fatalf("the session did not sign in to the good stand-in: %v", err)
			}
			for _, k := range kinds {
				t.Run(k.name, func(t *testing.T) {
					serverTLS, _ := k.leaf(host)
					bad := startPinStandIn(t, listenHost(host), serverTLS)
					st := pinSettings(t, host, bad.addr, ca.pool())
					fp, err := sessionLeaf(ctx, t, st)
					conns, signed := bad.counts()
					if fp != "" || err == nil || engine.CodeOf(err) != engine.CodeTLS || conns == 0 || signed != 0 {
						t.Fatalf("the session: fingerprint %q, %v (code %s), %d connections, %d sign-ins", fp, err, engine.CodeOf(err), conns, signed)
					}
					for _, program := range []string{programLoad, programDump} {
						said, err, old := runPinnedClient(t, program, st, fingerprintOf(good.der))
						if old != nil {
							if old.Fix != "mariadb.transfer.fix_client_verified" {
								t.Fatalf("%s refused with the fix %q", program, old.Fix)
							}
							t.Logf("%s %s is refused under TLS verified: %v", program, old.Found, old)
							continue
						}
						before := conns
						conns, signed = bad.counts()
						if conns == before {
							t.Fatalf("%s never reached the stand-in: the test proves nothing (%v %q)", program, err, said)
						}
						if signed != 0 || err == nil {
							t.Fatalf("%s sent its sign-in to a stand-in with a certificate the session refuses (%v %q)", program, err, said)
						}
						t.Logf("%s: %q", program, said)
					}
				})
			}
			t.Run("controls", func(t *testing.T) {
				for _, program := range []string{programLoad, programDump} {
					// Held to the stand-in's own certificate, the client
					// signs in: the stand-in and the client meet.
					sv := startPinStandIn(t, listenHost(host), goodTLS)
					st := pinSettings(t, host, sv.addr, ca.pool())
					said, _, old := runPinnedClient(t, program, st, fingerprintOf(good.der))
					if old != nil {
						t.Logf("%s %s is refused under TLS verified", program, old.Found)
						continue
					}
					if _, signed := sv.counts(); signed == 0 {
						t.Fatalf("%s held to the stand-in's own certificate did not sign in (%q)", program, said)
					}
					// Held to another certificate, it does not.
					other := fingerprintOf([]byte("another certificate"))
					said, err, _ := runPinnedClient(t, program, st, other)
					if _, signed := sv.counts(); signed != 1 || err == nil {
						t.Fatalf("%s held to another certificate signed in (%v %q)", program, err, said)
					}
					t.Logf("%s held to another certificate: %q", program, said)
					// A stand-in without TLS gets no sign-in.
					plain := startPinStandIn(t, listenHost(host), nil)
					pst := pinSettings(t, host, plain.addr, ca.pool())
					said, err, _ = runPinnedClient(t, program, pst, fingerprintOf(good.der))
					if conns, signed := plain.counts(); conns == 0 || signed != 0 || err == nil {
						t.Fatalf("%s and a stand-in without TLS: %d connections, %d sign-ins (%v %q)", program, conns, signed, err, said)
					}
					t.Logf("%s and a stand-in without TLS: %q", program, said)
				}
			})
		})
	}
}

// TestTheClientLibrarySkipsTheHostOnlyForTwoAddresses shows why the clients
// are held by a fingerprint and not given the session's authorities: given an
// authority (--ssl-ca) and --ssl-verify-server-cert, the client programs
// check the host of a certificate that authority signed for another name
// everywhere but on the host texts 127.0.0.1 and ::1 (Connector/C 3.4,
// my_auth.c, is_local_connection), where they send the sign-in. A client of
// the 3.3 library (programs older than 11.4) checks the host everywhere.
func TestTheClientLibrarySkipsTheHostOnlyForTwoAddresses(t *testing.T) {
	lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	ca := pinAuthorityOf(t, "cdmtest pin authority")
	serverTLS, _ := pinIssue(t, &ca, pinLeaf{dns: []string{"other.invalid"}})
	hosts := []string{"127.0.0.1", "::1", "127.0.0.2", "localhost"}
	if a := ownAddress(t); a != "" {
		hosts = append(hosts, a)
	}
	for _, program := range []string{programLoad, programDump} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		runner := transfer.LocalRunner{Dir: t.TempDir()}
		line, err := runner.Probe(ctx, engine.Command{Program: program, Version: versionCheck(program, true)})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		found, _ := transfer.Version(line, versionCheck(program, true))
		_, newer := transfer.Version(line, versionCheck(program, false))
		for _, host := range hosts {
			listen := host
			if host == "localhost" {
				listen = "127.0.0.1"
			}
			sv := startPinStandIn(t, listen, serverTLS)
			_, port, _ := net.SplitHostPort(sv.addr)
			args := []engine.Arg{{Text: "--defaults-file=", File: "options"}, {Text: "--user=u"}, {Text: "--protocol=TCP"},
				{Text: "--host=" + host}, {Text: "--port=" + port}, {Text: "--ssl"}, {Text: "--ssl-verify-server-cert"},
				{Text: "--ssl-ca=", File: "ca"}, {Text: "--plugin-dir=", File: "options"}}
			if program == programLoad {
				args = append(args, engine.Arg{Text: "--batch"}, engine.Arg{Text: "--execute=SELECT 1"})
			} else {
				args = append(args, engine.Arg{Text: "--"}, engine.Arg{Text: "d"})
			}
			files := []engine.CommandFile{
				{Name: "options", Content: engine.NewSecret("[client]\npassword=" + optionQuote(signinSecret) + "\n")},
				{Name: "ca", Content: engine.NewSecret(string(ca.pem()))},
			}
			var said []string
			ctx, cancel = context.WithTimeout(context.Background(), time.Minute)
			_ = runner.Run(ctx, engine.Command{Program: program, Args: args, Files: files, Output: engine.StreamLog,
				Version: versionCheck(program, true)}, nil, &bytes.Buffer{}, func(l string) { said = append(said, l) })
			cancel()
			conns, signed := sv.counts()
			want := newer && (host == "127.0.0.1" || host == "::1")
			t.Logf("%s %s, host %s: %d connections, signed in %v (%s)", program, found, host, conns, signed > 0, strings.Join(said, " | "))
			if conns == 0 {
				t.Errorf("%s never reached the stand-in on %s", program, host)
			}
			if (signed > 0) != want {
				t.Errorf("%s %s on host %s: signed in %v, want %v", program, found, host, signed > 0, want)
			}
		}
	}
}
