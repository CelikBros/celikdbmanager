package mariadb

import (
	"bytes"
	"context"
	"errors"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// switchToClearText switches the sign-in to mysql_clear_password ("Pluggable
// Authentication": the client part sends the password as it is) and returns
// what came back.
func switchToClearText(*testing.T) func(w *wire, answer []byte) string {
	return func(w *wire, _ []byte) string {
		w.write([]byte("\xfemysql_clear_password\x00"))
		b := w.read()
		w.denied()
		return string(bytes.TrimRight(b, "\x00"))
	}
}

// switchToDialog switches the sign-in to dialog and asks its password question
// (the first byte 4: "Authentication Plugin - PAM", the dialog's question
// types; the client part answers a first password question with the password
// it was given, without asking anyone) and returns what came back.
func switchToDialog(*testing.T) func(w *wire, answer []byte) string {
	return func(w *wire, _ []byte) string {
		w.write([]byte("\xfedialog\x00\x04Password: "))
		b := w.read()
		w.denied()
		return string(bytes.TrimRight(b, "\x00"))
	}
}

// askFullCachingSHA2 answers whatever the client sent first (the scramble of
// caching_sha2_password, or of mysql_native_password when the client cannot
// load the method) with perform_full_authentication, and plays the rest as
// fullCachingSHA2 does: the password in clear, or a request for the key,
// answered with the stand-in's own.
func askFullCachingSHA2(t *testing.T) func(w *wire, answer []byte) string {
	key, pub := serverKey(t)
	return func(w *wire, _ []byte) string {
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

// switchToOld switches the sign-in to mysql_old_password, whose answer is a
// weak hash of the password, and returns "answered" when the client answers.
func switchToOld(*testing.T) func(w *wire, answer []byte) string {
	return func(w *wire, _ []byte) string {
		w.write([]byte("\xfemysql_old_password\x00abcdefgh\x00"))
		b := w.read()
		w.denied()
		if len(b) > 0 && b[0] != 0 {
			return "answered"
		}
		return ""
	}
}

// TestTheClientProgramHandsThePasswordOverOnlyWhereTheSessionDoes: the client
// programs of export and import are started with the session's own
// connection (clientArgs), and a stand-in server reached through it learns the
// password only over the local socket. On TCP, whatever the TLS choice (none;
// encrypted, nothing verified; verified, with the client held to another
// certificate than the stand-in's, which receives no sign-in at all; verified,
// with the client held to the stand-in's own certificate, as it is when the
// session verified that one: pinArgs), a stand-in
// that switches the sign-in to a method
// that takes the password itself (in clear, through the dialog's question, or
// under a key of its own) receives nothing of it, and one that switches to
// mysql_old_password no answer, which the session's library refuses
// everywhere. Over the socket the client loads its methods and hands the
// password to the methods that take it, which is the control that the
// stand-in's scripts reach the password at all. Both programs, mariadb and
// mariadb-dump, are run (signInArgs).
func TestTheClientProgramHandsThePasswordOverOnlyWhereTheSessionDoes(t *testing.T) {
	lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	serverTLS, _ := selfSigned(t)
	otherTLS, _ := selfSigned(t)
	scripts := []struct {
		name   string
		method string
		script func(*testing.T) func(*wire, []byte) string
		takes  bool // the method hands the password over where it is loaded
	}{
		{"mysql_clear_password", "mysql_native_password", switchToClearText, true},
		{"dialog", "mysql_native_password", switchToDialog, true},
		{"sha256_password", "mysql_native_password", switchToSHA256, true},
		{"caching_sha2_password", "caching_sha2_password", askFullCachingSHA2, true},
		{"mysql_old_password", "mysql_native_password", switchToOld, false},
	}
	const (
		verifyUntrusted = "verify, untrusted certificate"
		verifyTrusted   = "verify, trusted certificate"
		socket          = "socket"
	)
	for _, program := range []string{programLoad, programDump} {
		for _, way := range []string{tlsOff, tlsEncrypt, verifyUntrusted, verifyTrusted, socket} {
			for _, c := range scripts {
				t.Run(program+" "+way+" "+c.name, func(t *testing.T) {
					network, choice, offered := "tcp", way, serverTLS
					switch way {
					case tlsOff:
						offered = nil
					case verifyUntrusted, verifyTrusted:
						choice = tlsVerify
					case socket:
						network, offered = "unix", nil
					}
					addr, result := signinStandIn(t, network, offered, c.method, c.script(t))
					values := map[string]string{fieldUser: "u"}
					if network == "unix" {
						values[fieldVia], values[fieldSocket] = viaSocket, addr
					} else {
						host, port, _ := net.SplitHostPort(addr)
						values[fieldVia], values[fieldHost], values[fieldPort], values[fieldTLS] = viaNetwork, host, port, choice
					}
					st, err := readTarget(engine.Target{Driver: ID, Values: values}, password(signinSecret))
					if err != nil {
						t.Fatal(err)
					}
					// The fingerprint the session would have read: the
					// stand-in's own certificate where the session would
					// have verified it, another one where not.
					pin := ""
					switch way {
					case verifyTrusted:
						pin = fingerprintOf(serverTLS.Certificates[0].Certificate[0])
					case verifyUntrusted:
						pin = fingerprintOf(otherTLS.Certificates[0].Certificate[0])
					}
					args, file, err := st.clientArgs(pin)
					if err != nil {
						t.Fatal(err)
					}
					files := []engine.CommandFile{file}
					if program == programLoad {
						args = append(args, engine.Arg{Text: "--batch"}, engine.Arg{Text: "--execute=SELECT 1"})
					} else {
						args = append(args, engine.Arg{Text: "--"}, engine.Arg{Text: "d"})
					}
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					runner := transfer.LocalRunner{Dir: t.TempDir()}
					cmd := engine.Command{Program: program, Args: args, Files: files, Output: engine.StreamLog,
						Version: (&session{settings: st}).clientCheck(program)}
					// The program runs only as the job would run it: after
					// its version check, which takes a client of an older
					// series only over the socket.
					var old *transfer.OldError
					if err := transfer.CheckClient(ctx, runner, cmd); errors.As(err, &old) {
						if network == "unix" {
							t.Fatalf("the client is refused over the socket: %v", err)
						}
						if _, ok := transfer.Version(program+" from "+old.Found+"-MariaDB", versionCheck(program, true)); !ok {
							t.Fatalf("the client is refused, and would be over a protected connection too: %v", err)
						}
						t.Logf("the client %s of an older series is refused over this connection, as it should be: %v", old.Found, err)
						return
					} else if err != nil {
						t.Fatal(err)
					}
					var out bytes.Buffer
					var said []string
					err = runner.Run(ctx, cmd, nil, &out, func(l string) { said = append(said, l) })
					r := result()
					if len(r.got) == 0 {
						t.Fatalf("the client sent the stand-in nothing: %v (it said %q)", err, said)
					}
					// Under TLS verified the server's certificate is
					// compared with the one the session verified in the
					// handshake, before anything of the sign-in.
					if way == verifyUntrusted && r.answered {
						t.Errorf("the client sent its sign-in to a server whose certificate is not the one it was held to (it said %q)", said)
					}
					if way == verifyTrusted && !r.answered {
						t.Errorf("held to the stand-in's own certificate, the client did not sign in at all: the test proves nothing (it said %q)", said)
					}
					// A switch to mysql_old_password may be answered only
					// where the server is known before the sign-in: a
					// client of an older series answers it (clientCheck).
					if r.password == "answered" {
						if way != socket {
							t.Errorf("the client answered a switch to mysql_old_password (it said %q)", said)
						} else {
							t.Logf("over a protected connection the client answered a switch to mysql_old_password")
						}
					}
					if err == nil {
						t.Error("the client signed in to the stand-in")
					}
					leaked := r.password != "" && strings.Contains(r.password, signinSecret) || bytes.Contains(r.got, []byte(signinSecret))
					switch {
					case way == socket && c.takes && !leaked:
						t.Errorf("over the socket the stand-in did not get the password through %s: the test proves nothing (it said %q)", c.name, said)
					case way != socket && leaked:
						t.Errorf("the stand-in server recovered the password through the client program (it said %q)", said)
					}
					if strings.Contains(out.String()+strings.Join(said, "\n"), signinSecret) {
						t.Error("the client program wrote the password")
					}
				})
			}
		}
	}
}
