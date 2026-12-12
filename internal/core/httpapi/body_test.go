package httpapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// serveOverTCP serves the env's server on a real loopback connection, where
// read deadlines exist, with the time for reading a body cut to limit.
func (e *env) serveOverTCP(limit time.Duration) string {
	e.t.Helper()
	e.srv.bodyTimeout = limit
	ts := httptest.NewServer(e.srv)
	e.t.Cleanup(ts.Close)
	_, p, _ := net.SplitHostPort(ts.Listener.Addr().String())
	e.srv.port = p
	return ts.Listener.Addr().String()
}

func TestARequestBodyMustArriveInTime(t *testing.T) {
	e := newEnv(t, nil)
	addr := e.serveOverTCP(300 * time.Millisecond)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The headers arrive, the body never does.
	start := time.Now()
	_, _ = io.WriteString(conn, "POST /api/v1/sign-in HTTP/1.1\r\nHost: "+addr+"\r\nContent-Type: application/json\r\n"+
		"X-CDM-Request: 1\r\nOrigin: http://"+addr+"\r\nContent-Length: 100\r\n\r\n{\"pass")
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 408") {
		t.Fatalf("a body that never arrives: %q %v; log: %s", status, err, e.log.String())
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the body was waited for %v", took)
	}
	if !strings.Contains(e.log.String(), " POST /api/v1/sign-in 408 ") {
		t.Fatalf("the log: %s", e.log.String())
	}
}

// The time for reading a body bounds the reading only: a console run that
// takes longer than it is not cut short.
func TestARunLongerThanTheBodyTimeIsNotCutShort(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	addr := e.serveOverTCP(200 * time.Millisecond)

	body, _ := json.Marshal(map[string]string{"script": "pause 1500; select 1"})
	req, err := http.NewRequest("POST", "http://"+addr+console+"/run", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CDM-Request", "1")
	req.Header.Set("Origin", "http://"+addr)
	req.Header.Set(PageKeyHeader, e.pageKey)
	req.AddCookie(&http.Cookie{Name: standalone.SessionCookie, Value: e.cookie})
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ran runJSON
	if err := json.NewDecoder(resp.Body).Decode(&ran); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %v", resp.StatusCode, err)
	}
	if len(ran.Results) != 2 || ran.Results[0].Error != nil || ran.Results[1].Error != nil {
		t.Fatalf("the run was cut short: %+v", ran.Results[0].Error)
	}
	if took := time.Since(start); took < 1500*time.Millisecond {
		t.Fatalf("the pause took %v", took)
	}
}
