package mariadb

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// pinChildEnv names the file that tells the child process of
// TestAVerifiedExportAndImportReachTheServerTheSessionVerified what to reach.
const pinChildEnv = "CDM_PIN_CHILD"

// pinPlan is what the parent hands the child.
type pinPlan struct {
	Port         string
	User         string
	PasswordFile string
	Socket       string
	Database     string
	// Privileged is an account of the private server whose rights reach
	// beyond its databases (every right on every database), with the same
	// password.
	Privileged string
	// Cert and Key are the files the server reads; Other and OtherKey a
	// second certificate of the same authority for the same names.
	Cert, Key, Other, OtherKey string
}

// writePEM writes a certificate and its key for a private server: files the
// server's account may read, in a folder of the test's own.
func writePEM(t *testing.T, dir, name string, k pinKey) (string, string) {
	t.Helper()
	cert := filepath.Join(dir, name+".pem")
	key := filepath.Join(dir, name+".key")
	der, err := x509.MarshalECPrivateKey(k.key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: k.der}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	return cert, key
}

// TestAVerifiedExportAndImportReachTheServerTheSessionVerified: on a private
// server with a certificate an authority of the test's own signed for
// localhost and 127.0.0.1, which only a child process of this test trusts
// (SSL_CERT_FILE, read by Go's crypto/x509 on Linux; the client programs
// are given an environment of their own without it), an export and an import
// under TLS verified run through the client programs, held to the server's
// certificate by its fingerprint: the export writes the rows, the import puts
// them back. Then the server is given another certificate of the same
// authority (FLUSH SSL): a plan made before runs no statement, and the client
// says why before it signs in; a plan made again names the new certificate.
func TestAVerifiedExportAndImportReachTheServerTheSessionVerified(t *testing.T) {
	if os.Getenv(pinChildEnv) != "" {
		t.Skip("in the child")
	}
	lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	ca := pinAuthorityOf(t, "cdmtest pin authority")
	names := pinLeaf{dns: []string{"localhost"}, ips: []net.IP{net.ParseIP("127.0.0.1")}}
	_, first := pinIssue(t, &ca, names)
	_, second := pinIssue(t, &ca, names)
	dir, err := os.MkdirTemp("/tmp", "cdmtest_pinc_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cert, key := writePEM(t, dir, "server", first)
	other, otherKey := writePEM(t, dir, "other", second)
	l := pinListen(t, "127.0.0.1")
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	sv := privateServerWith(t, "cdmtest_pin_", "--skip-networking=0", "--bind-address=127.0.0.1", "--port="+port,
		"--ssl-cert="+cert, "--ssl-key="+key)
	secret := make([]byte, 18)
	_, _ = rand.Read(secret)
	pw := hex.EncodeToString(secret)
	const user, database, privileged = "cdmtest_pin_u", "cdmtest_pin_db", "cdmtest_pin_p"
	sv.root(t, "CREATE DATABASE "+database+" CHARACTER SET utf8mb4",
		"CREATE TABLE "+database+".t (a int PRIMARY KEY, b varchar(20)) ENGINE=InnoDB",
		"INSERT INTO "+database+".t VALUES (1, 'one'), (2, 'two'), (3, 'three')",
		// For each name the server may give a connection from 127.0.0.1,
		// so that no account the installer made takes it.
		"CREATE USER "+user+"@'localhost' IDENTIFIED BY '"+pw+"'",
		"CREATE USER "+user+"@'127.0.0.1' IDENTIFIED BY '"+pw+"'",
		// The name's underscores escaped: a grant's database is a pattern.
		"GRANT ALL PRIVILEGES ON `cdmtest\\_pin\\_db`.* TO "+user+"@'localhost'",
		"GRANT ALL PRIVILEGES ON `cdmtest\\_pin\\_db`.* TO "+user+"@'127.0.0.1'",
		// An account of this private server only, whose rights reach every
		// database.
		"CREATE USER "+privileged+"@'localhost' IDENTIFIED BY '"+pw+"'",
		"CREATE USER "+privileged+"@'127.0.0.1' IDENTIFIED BY '"+pw+"'",
		"GRANT ALL PRIVILEGES ON *.* TO "+privileged+"@'localhost'",
		"GRANT ALL PRIVILEGES ON *.* TO "+privileged+"@'127.0.0.1'")
	private := t.TempDir()
	pwFile := filepath.Join(private, "pw")
	if err := os.WriteFile(pwFile, []byte(pw), 0o600); err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(private, "ca.pem")
	if err := os.WriteFile(caFile, ca.pem(), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, _ := json.Marshal(pinPlan{Port: port, User: user, PasswordFile: pwFile, Socket: sv.socket, Database: database, Privileged: privileged,
		Cert: cert, Key: key, Other: other, OtherKey: otherKey})
	planFile := filepath.Join(private, "plan.json")
	if err := os.WriteFile(planFile, plan, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPinnedChild$", "-test.v", "-test.count=1")
	child.Env = append(os.Environ(), "SSL_CERT_FILE="+caFile, pinChildEnv+"="+planFile)
	child.WaitDelay = 5 * time.Second
	out, err := child.CombinedOutput()
	if strings.Contains(string(out), pw) {
		t.Error("the child printed the password")
	}
	t.Logf("child:\n%s", out)
	if err != nil || !strings.Contains(string(out), "--- PASS: TestPinnedChild") {
		t.Fatalf("the child failed: %v", err)
	}
}

// TestPinnedChild is the child of
// TestAVerifiedExportAndImportReachTheServerTheSessionVerified; it runs only
// when started by it.
func TestPinnedChild(t *testing.T) {
	planFile := os.Getenv(pinChildEnv)
	if planFile == "" {
		t.Skip("started only by TestAVerifiedExportAndImportReachTheServerTheSessionVerified")
	}
	b, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatal(err)
	}
	var p pinPlan
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	pwb, err := os.ReadFile(p.PasswordFile)
	if err != nil {
		t.Fatal(err)
	}
	pw := string(pwb)
	certFingerprint := func(file string) string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		blk, _ := pem.Decode(b)
		return fingerprintOf(blk.Bytes)
	}
	rows := func() string {
		out, err := rootRun(rootCallLimit, "mariadb", p.Socket, "-N", "-B", "-e",
			"SELECT IFNULL(GROUP_CONCAT(a, ':', b ORDER BY a), '') FROM "+p.Database+".t")
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const all = "1:one,2:two,3:three"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	runner := transfer.LocalRunner{Dir: t.TempDir()}
	nonce := 0
	for _, host := range []string{"127.0.0.1", "localhost"} {
		es, err := New().Open(ctx, engine.Target{Driver: ID, Values: map[string]string{fieldVia: viaNetwork, fieldHost: host,
			fieldPort: p.Port, fieldTLS: tlsVerify, fieldUser: p.User}}, password(pw))
		if err != nil {
			t.Fatalf("%s: the session under TLS verified: %v", host, err)
		}
		s := es.(*session)
		if host == "127.0.0.1" {
			fingerprintFollowsTheSignInsRules(ctx, t, s.settings, p.Privileged, certFingerprint(p.Cert))
		}
		cmd, err := s.Export(ctx, engine.ExportRequest{Database: engine.Path{p.Database}, Content: engine.ContentBoth,
			Options: map[string]string{optionDropFirst: "true"}})
		if err != nil {
			t.Fatalf("%s: export: %v", host, err)
		}
		want := "--ssl-fp=" + certFingerprint(p.Cert)
		if !strings.Contains(argTexts(cmd.Args), " "+want+" ") {
			t.Fatalf("%s: the export is not held to the server's certificate: %s", host, argTexts(cmd.Args))
		}
		var old *transfer.OldError
		if err := transfer.CheckClient(ctx, runner, cmd); errors.As(err, &old) {
			if old.Fix != "mariadb.transfer.fix_client_verified" {
				t.Fatalf("refused with the fix %q", old.Fix)
			}
			t.Logf("the client programs %s are refused under TLS verified: %v", old.Found, old)
			_ = s.Close()
			return
		} else if err != nil {
			t.Fatal(err)
		}
		var dump bytes.Buffer
		var said []string
		if err := runner.Run(ctx, cmd, nil, &dump, func(l string) { said = append(said, l) }); err != nil {
			t.Fatalf("%s: the export failed: %v %q", host, err, said)
		}
		if !strings.Contains(dump.String(), "CREATE TABLE `t`") || !strings.Contains(dump.String(), "'three'") {
			t.Fatalf("%s: the export did not write the table and its rows", host)
		}
		if _, err := rootRun(rootCallLimit, "mariadb", p.Socket, "-e", "DELETE FROM "+p.Database+".t"); err != nil {
			t.Fatal(err)
		}
		nonce++
		req := engine.ImportRequest{Database: engine.Path{p.Database}, Nonce: "pin" + strconv.Itoa(nonce), TimeLimit: time.Minute}
		plan, err := s.Import(ctx, req)
		if err != nil {
			var ee *engine.Error
			errors.As(err, &ee)
			t.Fatalf("%s: import: %v %+v", host, err, ee)
		}
		if !strings.Contains(argTexts(plan.Command.Args), " "+want+" ") {
			t.Fatalf("%s: the import is not held to the server's certificate: %s", host, argTexts(plan.Command.Args))
		}
		said = nil
		if err := runner.Run(ctx, plan.Command, bytes.NewReader(dump.Bytes()), nil, func(l string) { said = append(said, l) }); err != nil {
			t.Fatalf("%s: the import failed: %v %q", host, err, said)
		}
		if got := rows(); got != all {
			t.Fatalf("%s: after the import the table holds %q", host, got)
		}
		t.Logf("%s: export and import under TLS verified, held to %s", host, want)
		if host != "localhost" {
			_ = s.Close()
			continue
		}
		// Another certificate: a plan made before it runs nothing, and the
		// client says why; a plan made again names the new one.
		nonce++
		req.Nonce = "pin" + strconv.Itoa(nonce)
		before, err := s.Import(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		swap := func(cert, key string) {
			for from, to := range map[string]string{cert: p.Cert, key: p.Key} {
				b, err := os.ReadFile(from)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(to, b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := rootRun(rootCallLimit, "mariadb", p.Socket, "-e", "FLUSH SSL"); err != nil {
				t.Fatalf("FLUSH SSL: %v %s", err, out)
			}
		}
		saved := filepath.Join(t.TempDir(), "first")
		savedCert, savedKey := saved+".pem", saved+".key"
		for from, to := range map[string]string{p.Cert: savedCert, p.Key: savedKey} {
			b, _ := os.ReadFile(from)
			_ = os.WriteFile(to, b, 0o600)
		}
		swap(p.Other, p.OtherKey)
		defer swap(savedCert, savedKey)
		if _, err := rootRun(rootCallLimit, "mariadb", p.Socket, "-e", "DELETE FROM "+p.Database+".t"); err != nil {
			t.Fatal(err)
		}
		said = nil
		err = runner.Run(ctx, before.Command, bytes.NewReader(dump.Bytes()), nil, func(l string) { said = append(said, l) })
		if err == nil || !strings.Contains(strings.Join(said, " "), "ingerprint") {
			t.Fatalf("a plan held to the old certificate: %v %q", err, said)
		}
		if got := rows(); got != "" {
			t.Fatalf("a plan held to the old certificate ran: the table holds %q", got)
		}
		t.Logf("held to the old certificate, the client said %q", said)
		nonce++
		req.Nonce = "pin" + strconv.Itoa(nonce)
		again, err := s.Import(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(argTexts(again.Command.Args), " --ssl-fp="+certFingerprint(p.Other)+" ") {
			t.Fatalf("the plan made again does not name the new certificate: %s", argTexts(again.Command.Args))
		}
		_ = s.Close()
	}
}

// fingerprintFollowsTheSignInsRules: the connection serverFingerprint makes is
// held to the rules every connection of the session is held to (checked). The
// session's own settings get the server's certificate; settings bound to a
// list of databases that does not hold the account's one are refused with
// CodeDatabaseNotListed and get no fingerprint; an account whose rights reach
// every database gets the certificate where privileged accounts are not
// refused, and CodePrivileged with no fingerprint where they are.
func fingerprintFollowsTheSignInsRules(ctx context.Context, t *testing.T, st settings, privileged, want string) {
	t.Helper()
	ask := func(st settings) (string, error) { return (&session{settings: st}).serverFingerprint(ctx) }
	refused := func(what string, st settings, code engine.Code) {
		t.Helper()
		fp, err := ask(st)
		var ee *engine.Error
		if fp != "" || !errors.As(err, &ee) || ee.Code != code {
			t.Fatalf("%s: the fingerprint's connection answered %q, %v; want %s and no fingerprint", what, fp, err, code)
		}
		t.Logf("%s: refused, %s", what, ee.Code)
	}
	if fp, err := ask(st); err != nil || fp != want {
		t.Fatalf("the session's own settings: %q, %v; want %s", fp, err, want)
	}
	other := st
	other.listed = engine.NewListed([]string{"cdmtest_pin_elsewhere"})
	refused("bound to another database", other, engine.CodeDatabaseNotListed)
	wide := st
	wide.user, wide.refuse, wide.listed = privileged, false, nil
	if fp, err := ask(wide); err != nil || fp != want {
		t.Fatalf("the account of every database, not refused: %q, %v; want %s", fp, err, want)
	}
	wide.refuse = true
	refused("the account of every database, refused", wide, engine.CodePrivileged)
}
