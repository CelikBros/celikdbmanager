package httpapi

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The fifth review's attack, through real connections: four connections send
// the head of a sign-in and a few bytes of its body, eight more do the same
// with sign-outs, and none of them sends the rest. They hold their connections
// and nothing else: a sign-in made meanwhile is answered at once, and so is a
// request without a sign-in that carries a body.
func TestIdleConnectionsWithPartBodiesKeepNobodyFromSigningIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	// The bodies may take 30 seconds to arrive: the attack outlives the test.
	addr := e.serveOverTCP(30 * time.Second)

	hold := func(path string) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if _, err := io.WriteString(conn, "POST "+path+" HTTP/1.1\r\nHost: "+addr+"\r\nContent-Type: application/json\r\n"+
			"X-CDM-Request: 1\r\nOrigin: http://"+addr+"\r\nContent-Length: 200\r\n\r\n{\"pass"); err != nil {
			t.Fatal(err)
		}
	}
	for range maxAttempts {
		hold("/api/v1/sign-in")
	}
	for range maxAnonymous + 1 {
		hold("/api/v1/sign-out")
	}
	// Time for the server to take every one of them to the body's reading.
	time.Sleep(500 * time.Millisecond)

	client := &http.Client{Timeout: 5 * time.Second}
	post := func(path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest("POST", "http://"+addr+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CDM-Request", "1")
		req.Header.Set("Origin", "http://"+addr)
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("%s was answered after %v", path, took)
		}
		return resp
	}
	if resp := post("/api/v1/sign-in", `{"password":"`+adminPassword+`"}`); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("a sign-in behind %d idle connections: %d", 2*maxAttempts+maxAnonymous+1, resp.StatusCode)
	}
	if resp := post("/api/v1/sign-out", `{}`); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("a sign-out behind idle connections: %d", resp.StatusCode)
	}
	if len(e.srv.attempts) != 0 || len(e.srv.anonymous) != 0 {
		t.Fatalf("slots held by requests whose bodies have not arrived: %d attempts, %d others",
			len(e.srv.attempts), len(e.srv.anonymous))
	}
}

// The attempts gate admits four setup or sign-in requests at work at once,
// those queued at the attempt lock included, and refuses the fifth at once.
// The four is written here on purpose, not maxAttempts: the size is part of the
// design (see maxAttempts), and changing it must change this test.
func TestTheAttemptsGateAdmitsFourAndRefusesTheFifth(t *testing.T) {
	e := newEnv(t, nil)
	// The first setup, with the right code, stops inside the attempt lock
	// (WhenSetUp's function runs under it) until the test lets it go.
	inside, release := make(chan struct{}), make(chan struct{})
	e.auth.WhenSetUp(func() {
		close(inside)
		<-release
	})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	answers := make(chan int, 8)
	attempt := func(code string) {
		req := e.anonymous("POST", "/api/v1/setup", `{"setup_code":"`+code+`","password":"`+adminPassword+`"}`)
		rec := httptest.NewRecorder()
		e.srv.ServeHTTP(rec, req)
		answers <- rec.Code
	}
	go attempt(e.setupCode)
	<-inside
	// Three more, which wait for the attempt lock.
	for range 3 {
		go attempt("WRONG-WRONG-WRONG-WRONG")
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(e.srv.attempts) != 4 {
		if time.Now().After(deadline) {
			t.Fatalf("%d attempts admitted, want 4", len(e.srv.attempts))
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case code := <-answers:
		t.Fatalf("an attempt was answered %d while the lock was held", code)
	default:
	}
	// The fifth is refused at once.
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, e.anonymous("POST", "/api/v1/sign-in", `{"password":"`+adminPassword+`"}`))
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), codeTooManyAttempts) {
		t.Fatalf("the fifth attempt: %d %s", rec.Code, rec.Body.String())
	}
	close(release)
	got := map[int]int{}
	for range 4 {
		select {
		case code := <-answers:
			got[code]++
		case <-time.After(5 * time.Second):
			t.Fatalf("the admitted attempts did not end: %v", got)
		}
	}
	if got[http.StatusNoContent] != 1 {
		t.Fatalf("the answers: %v", got)
	}
	if len(e.srv.attempts) != 0 {
		t.Fatal("an attempt kept its slot after it ended")
	}
}
