package mariadb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"sync"

	"github.com/go-sql-driver/mysql"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Under TLS verified the client programs of an export or an import are held
// to the one certificate the session's own verification accepted for the host
// the person entered, by that certificate's fingerprint.
//
// Why not the authorities the session trusts, given to the programs with
// --ssl-ca: the programs' library (Connector/C, carried by the server's source
// as its libmariadb submodule: 3.4.10 in 11.8.9) checks the host by rules of
// its own, which accept certificates the session refuses.
//   - It does not check the host at all where the host entered is the text
//     "127.0.0.1" or "::1" (and "localhost" on Windows): plugins/auth/my_auth.c,
//     is_local_connection() and send_client_reply_packet(), which then asks
//     only MARIADB_TLS_VERIFY_TRUST of a certificate when authorities are
//     given; every other address and every name is checked. Seen in the lab
//     with the programs of 11.8.9: a certificate an authority signed for
//     another name or another address is taken on 127.0.0.1 and ::1, and
//     refused on 127.0.0.2, on the machine's own address of another network
//     and on the name localhost (TestTheClientLibrarySkipsTheHostOnlyForTwoAddresses).
//   - Where it checks the host (libmariadb/secure/openssl.c,
//     ma_tls_verify_server_cert: X509_check_host, then X509_check_ip_asc, with
//     no flags), a certificate without a DNS name in its subjectAltName
//     matches by its subject's common name; the session's verification (Go's
//     crypto/x509, Certificate.VerifyHostname) never reads the common name.
//
// The fingerprint option instead (--ssl-fp, "Server certificate fingerprint",
// the server's include/sslopt-longopts.h from 11.4.2; Connector/C's
// MARIADB_OPT_TLS_PEER_FP) compares the digest of the certificate the server
// presents with the one given, in the TLS handshake, before the client writes
// its first byte of the sign-in (the packet that names the user):
//   - 3.4.10 (my_auth.c, send_client_reply_packet): with a fingerprint the
//     check asked is MARIADB_TLS_VERIFY_FINGERPRINT and
//     MARIADB_TLS_VERIFY_PERIOD (no authority and no host: the fingerprint
//     takes their place); ma_tls.c, ma_pvio_tls_verify_server_cert, compares
//     it (ma_pvio_tls_check_fp) and on a difference sets
//     MARIADB_TLS_VERIFY_FINGERPRINT, which is above MARIADB_TLS_VERIFY_AUTO,
//     so the connection ends ("goto error") before the user's name is
//     written. The same holds from 3.4.2.
//   - 3.4.1 (11.6.1) skips every check, the fingerprint's included, under
//     --skip-ssl-verify-server-cert (ma_tls.c: "Skip peer certificate
//     verification" returns at once); so the programs are given
//     --ssl-verify-server-cert as well, under which it compares the
//     fingerprint (openssl.c, ma_tls_verify_server_cert with
//     MARIADB_TLS_VERIFY_FINGERPRINT) and ends the connection on a difference
//     (MARIADB_TLS_VERIFY_FINGERPRINT is above MARIADB_TLS_VERIFY_TRUST).
//   - 3.4.0 (11.4.2, 11.5.1; ma_pvio.c, ma_pvio_start_ssl) verifies the chain
//     against the system's authorities and the host as above, then compares
//     the fingerprint; either failing ends the connection. That is more than
//     the session asks, never less: such a client refuses some certificates
//     the session takes (one an authority signed that only the session
//     trusts), and takes none it refuses.
//
// The digest is SHA-256 of the certificate as the server sent it (DER): the
// library picks the digest by the length of the hex text (ma_tls.c,
// ma_pvio_tls_compare_fp: 64 hex digits are SHA-256, from 3.4.0). The library
// of 3.3 compares SHA-1 only, and the programs of those series have no
// --ssl-fp; they are not taken over TCP under TLS verified (clientCheck).
//
// The certificate is the one the session's own verification accepted on a
// connection the session makes for this alone (serverFingerprint): the same
// settings as every connection of the session (config), checked as each is
// (checked), its certificate read in tls.Config.VerifyConnection, which
// crypto/tls calls only after the chain and the host were verified, and
// taken only where crypto/tls says it verified the chain
// (tls.ConnectionState.VerifiedChains). A server that presents another
// certificate when the client connects, even one the session would accept
// (a renewed one, another server behind the same name), is refused by the
// client before the sign-in, and the client's words say so in the job's log
// ("Fingerprint validation of peer certificate failed"); nothing falls back
// to another check. The import's plan names the fingerprint, so that a
// certificate that changed between the plan and the run gives a new plan to
// confirm.

// errNoFingerprint refuses a command whose connection would be verified
// without the fingerprint, or carry one where it is not verified.
var errNoFingerprint = &engine.Error{Code: engine.CodeTLS, Position: -1,
	Message: "the certificate the server presented could not be read from the session's verified connection, so the client programs could not be held to it"}

// pinned reports whether the client programs are held to the server's
// certificate: TLS verified over TCP.
func (st settings) pinned() bool {
	return st.network != "unix" && st.tls != nil && !st.tls.InsecureSkipVerify
}

// validFingerprint reports whether fp is a SHA-256 digest in lower-case hex.
func validFingerprint(fp string) bool {
	if len(fp) != 2*sha256.Size {
		return false
	}
	for i := 0; i < len(fp); i++ {
		if c := fp[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// pinArgs are the client's options under TLS verified: TLS, the server's
// certificate verified (which the library of 3.4.1 needs to compare the
// fingerprint at all), and the fingerprint. The fingerprint is not secret: it
// is a digest of what the server shows every client.
func pinArgs(fingerprint string) []engine.Arg {
	return []engine.Arg{{Text: "--ssl"}, {Text: "--ssl-verify-server-cert"}, {Text: "--ssl-fp=" + fingerprint}}
}

// fingerprintOf is the fingerprint of a certificate (DER).
func fingerprintOf(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// pinTLS is the session's own TLS, verifying as every connection of the
// session does, that keeps the certificate it verified: taken only where
// crypto/tls verified the chain (VerifiedChains), and answered by taken as
// its fingerprint ("" when none was).
func (st settings) pinTLS() (*tls.Config, func() string) {
	var (
		mu   sync.Mutex
		leaf []byte
	)
	tc := st.tls.Clone()
	tc.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.VerifiedChains) == 0 || len(cs.PeerCertificates) == 0 {
			return errNoFingerprint
		}
		mu.Lock()
		leaf = bytes.Clone(cs.PeerCertificates[0].Raw)
		mu.Unlock()
		return nil
	}
	return tc, func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(leaf) == 0 {
			return ""
		}
		return fingerprintOf(leaf)
	}
}

// serverFingerprint connects once as every connection of the session does,
// takes the certificate the session's verification accepted on it (pinTLS),
// closes it and answers that certificate's fingerprint. A closed session
// makes no connection, as pin refuses it (errSessionClosed).
func (s *session) serverFingerprint(ctx context.Context) (string, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return "", errSessionClosed
	}
	st := s.settings
	if !st.pinned() {
		return "", errNoFingerprint
	}
	tc, taken := st.pinTLS()
	cfg := st.config()
	cfg.TLS = tc
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return "", invalid("the connection settings could not be prepared")
	}
	conn, err := checked{Connector: connector, network: st.network, protected: st.protected(), refuse: st.refuse, listed: st.listed}.Connect(ctx)
	if err != nil {
		return "", s.wrap(ctx, err)
	}
	_ = conn.Close()
	fp := taken()
	if fp == "" {
		return "", errNoFingerprint
	}
	return fp, nil
}
