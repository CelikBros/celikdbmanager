package mariadb

import (
	"context"
	"crypto/tls"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// A closed session asks the server for no certificate: serverFingerprint
// refuses with errSessionClosed and makes no connection (a listener of the
// test's own, which would take one, counts none).
func TestAClosedSessionMakesNoConnectionForTheFingerprint(t *testing.T) {
	l := pinListen(t, "127.0.0.1")
	var taken atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			taken.Add(1)
			_ = c.Close()
		}
	}()
	s := &session{settings: settings{network: "tcp", address: l.Addr().String(), user: "cdmtest",
		tls: &tls.Config{ServerName: "localhost", MinVersion: tls.VersionTLS12}}}
	if !s.settings.pinned() {
		t.Fatal("the settings are not verified")
	}
	s.closed = true
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fp, err := s.serverFingerprint(ctx)
	_ = l.Close()
	<-done
	if fp != "" || !errors.Is(err, errSessionClosed) {
		t.Fatalf("a closed session answered %q, %v", fp, err)
	}
	if n := taken.Load(); n != 0 {
		t.Fatalf("a closed session made %d connections", n)
	}
}
