package httpapi

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// serveWithWriteWait serves the env's server over TCP with each write's time
// cut to wait.
func (e *env) serveWithWriteWait(wait time.Duration) string {
	e.t.Helper()
	e.srv.writeWait = wait
	return e.serveOverTCP(10 * time.Second)
}

// A request on a kept-alive connection, made long after the write deadline of
// the request before it passed: the server's own interim answer ("100
// Continue", which a client that asks for it waits for before it sends the
// body) is written, not refused by the old deadline, and the request is
// answered. (Go's server, as of Go 1.27.1, also clears the write deadline
// after each request; this checks the outcome, whichever of the two gives it.)
func TestALaterRequestOnTheSameConnectionIsNotHeldToAnOldDeadline(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	addr := e.serveWithWriteWait(200 * time.Millisecond)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.WriteString(conn, "GET /api/v1/state HTTP/1.1\r\nHost: "+addr+"\r\n\r\n")
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	// Well past the first request's write deadline.
	time.Sleep(600 * time.Millisecond)
	body := `{"password":"` + adminPassword + `"}`
	_, _ = io.WriteString(conn, "POST /api/v1/sign-in HTTP/1.1\r\nHost: "+addr+"\r\nContent-Type: application/json\r\n"+
		"X-CDM-Request: 1\r\nOrigin: http://"+addr+"\r\nExpect: 100-continue\r\nContent-Length: "+strconv.Itoa(len(body))+"\r\n\r\n")
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "HTTP/1.1 100 ") {
		t.Fatalf("the interim answer: %q %v", line, err)
	}
	if _, err := r.ReadString('\n'); err != nil { // the blank line after it
		t.Fatal(err)
	}
	_, _ = io.WriteString(conn, body)
	resp, err = http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("the sign-in: %v %v", resp, err)
	}
	resp.Body.Close()
}

// An answer the handler leaves for the server to write when it returns (a
// status only, no body) after it worked longer than the write bound: that last
// write gets its own time, and the answer arrives.
func TestAnAnswerWrittenAfterALongHandlerArrives(t *testing.T) {
	e := newEnv(t, nil)
	addr := e.serveWithWriteWait(200 * time.Millisecond)
	e.srv.mux.HandleFunc("GET /test-quiet", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(600 * time.Millisecond)
	})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.WriteString(conn, "GET /test-quiet HTTP/1.1\r\nHost: "+addr+"\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer: %v %v", resp, err)
	}
	resp.Body.Close()
}

// A client that reads slowly but steadily gets the whole of a long answer: the
// bound is on each write, given when the write is made, not on the answer as
// a whole. Here each write has one second, and the answer (a screens' file of
// 16 MiB, written in pieces) takes the client about three seconds to read. (A
// system's buffers hold megabytes of it, and Linux wakes a blocked writer only
// once a large part of its buffer is free, so the bound must allow for that.)
func TestASlowReaderGetsTheWholeAnswer(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 16<<20)
	e := newEnv(t, fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>screens</title>")},
		"assets/big.js": {Data: big},
	})
	addr := e.serveWithWriteWait(time.Second)
	got, took := slowRead(t, addr, "/assets/big.js")
	t.Logf("%d of %d bytes in %v", got, len(big), took.Round(time.Millisecond))
	if got != len(big) {
		t.Fatalf("the answer was cut at %d of %d bytes after %v", got, len(big), took)
	}
	if took < time.Second {
		t.Fatalf("the answer was read in %v: the reader was not slow, the test proves nothing", took)
	}
}

// slowRead reads an answer 256 KiB at a time, every 50 ms, and returns how
// many bytes of its body came and how long they took.
func slowRead(t *testing.T, addr, path string) (int, time.Duration) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// A small buffer on the reader's side, so that what the reader has not
	// taken holds the server's write back.
	_ = conn.(*net.TCPConn).SetReadBuffer(64 << 10)
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	_, _ = io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: "+addr+"\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReaderSize(conn, 64<<10), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	start := time.Now()
	var got int
	buf := make([]byte, 256<<10)
	for {
		n, err := io.ReadFull(resp.Body, buf)
		got += n
		if err != nil {
			return got, time.Since(start)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// An answer of 16 MiB written in one write (as a console run's answer is) to a
// client that reads slowly but steadily arrives whole: it is passed on in
// pieces of writePiece, each with its own deadline.
func TestALongAnswerWrittenAtOnceReachesASlowReader(t *testing.T) {
	e := newEnv(t, nil)
	addr := e.serveWithWriteWait(time.Second)
	big := bytes.Repeat([]byte("x"), 16<<20)
	e.srv.mux.HandleFunc("GET /test-big", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(big)
	})
	got, took := slowRead(t, addr, "/test-big")
	t.Logf("%d of %d bytes in %v", got, len(big), took.Round(time.Millisecond))
	if got != len(big) {
		t.Fatalf("the answer was cut at %d of %d bytes after %v", got, len(big), took)
	}
	if took < time.Second {
		t.Fatalf("the answer was read in %v: the reader was not slow, the test proves nothing", took)
	}
}

// A client that keeps taking pieces of a long answer written at once, slowly
// but steadily, is not cut by the bound on each piece, though the whole answer
// takes many times that bound to be written; and the server's own write is
// timed, so that a system that took the whole answer into its buffers at once
// cannot make the test pass for nothing. (One deadline for the whole answer
// fails here: the seventh review's M29.)
func TestAProgressingReaderOfALongAnswerIsNotCutByThePieceBound(t *testing.T) {
	e := newEnv(t, nil)
	const wait = 500 * time.Millisecond
	addr := e.serveSmall(wait, time.Minute)
	big := bytes.Repeat([]byte("x"), 16<<20)
	wrote := make(chan time.Duration, 1)
	e.srv.mux.HandleFunc("GET /test-big", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		_, _ = w.Write(big)
		wrote <- time.Since(start)
	})
	got, took := slowRead(t, addr, "/test-big")
	server := <-wrote
	t.Logf("%d of %d bytes in %v; the server wrote for %v", got, len(big), took.Round(time.Millisecond), server.Round(time.Millisecond))
	if got != len(big) {
		t.Fatalf("the answer was cut at %d of %d bytes after %v", got, len(big), took)
	}
	if server < 4*wait {
		t.Fatalf("the server wrote for %v only: the system took the answer in, and the test proves nothing", server)
	}
}

// The same reader, when the whole answer may take no longer than 1.5 seconds
// (writeTotal, two minutes in the program): the answer is cut once that time
// has passed, though every piece was taken in its own time.
func TestAnAnswerIsCutOnceItsWholeTimeHasPassed(t *testing.T) {
	e := newEnv(t, nil)
	const total = 1500 * time.Millisecond
	addr := e.serveSmall(500*time.Millisecond, total)
	big := bytes.Repeat([]byte("x"), 16<<20)
	wrote := make(chan time.Duration, 1)
	e.srv.mux.HandleFunc("GET /test-big", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		_, _ = w.Write(big)
		wrote <- time.Since(start)
	})
	got, took := slowRead(t, addr, "/test-big")
	server := <-wrote
	t.Logf("%d of %d bytes in %v; the server wrote for %v", got, len(big), took.Round(time.Millisecond), server.Round(time.Millisecond))
	if got == len(big) {
		t.Fatalf("the whole answer arrived in %v, past its time", took)
	}
	if server < total-100*time.Millisecond || server > total+2*time.Second {
		t.Fatalf("the write ended after %v, the answer's time being %v", server, total)
	}
}
