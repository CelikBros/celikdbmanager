package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// --- the store's bounds, through the API ---------------------------------

// A value past its bound is refused as the form's other errors are: 400,
// invalid_request, the field, and the bound in the message, never the value.
func TestAValuePastItsBoundIsAFieldError(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	long := strings.Repeat("h", standalone.MaxValueBytes+1)
	for _, c := range []struct {
		name    string
		values  map[string]string
		secrets map[string]string
		field   string
		limit   string
	}{
		{"a host", map[string]string{"via": "network", "host": long, "port": "5432", "user": "app"},
			map[string]string{"password": coretest.Password}, "host", "1024"},
		{"a port", map[string]string{"via": "network", "host": "db", "port": strings.Repeat("5", standalone.MaxValueBytes+1), "user": "app"},
			map[string]string{"password": coretest.Password}, "port", "1024"},
		{"a password", map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"},
			map[string]string{"password": e.secret(strings.Repeat("p", standalone.MaxSecretBytes+1))}, "password", "4096"},
	} {
		body := map[string]any{"name": "main", "driver": coretest.ID, "values": c.values, "secrets": c.secrets}
		for _, rec := range []*httptest.ResponseRecorder{e.do("POST", "/api/v1/connections", body), e.put(id, body)} {
			var out struct{ Error apiError }
			e.want(rec, http.StatusBadRequest, codeInvalidRequest, &out)
			if out.Error.Field != c.field || !strings.Contains(out.Error.Message, c.limit) || strconv.Itoa(out.Error.Limit) != c.limit ||
				strings.Contains(rec.Body.String(), strings.Repeat("h", 100)) || strings.Contains(rec.Body.String(), strings.Repeat("5", 100)) {
				t.Fatalf("%s: %s", c.name, rec.Body.String())
			}
		}
	}
}

// storedRecord is a saved connection as the store file holds it.
type storedRecord struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Version uint64            `json:"version"`
	Driver  string            `json:"driver"`
	Values  map[string]string `json:"values"`
	Secrets map[string]any    `json:"secrets"`
}

// replaceConnections writes records into the store file in dir, by hand, keeping
// its key, and returns the part of what they cost that is their text (see
// standalone's recordCost): each as encoding/json writes it, plus 5, and the
// list's brackets and newline, 3.
func replaceConnections(t *testing.T, dir string, records []storedRecord, raw bool) int {
	t.Helper()
	path := filepath.Join(dir, standalone.StoreFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]json.RawMessage
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	list, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if raw {
		// Written by hand, without the escaping this program writes.
		list = []byte(strings.ReplaceAll(string(list), `<`, "<"))
	}
	f["connections"] = list
	out, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	cost := 3
	for _, r := range records {
		b, _ := json.Marshal(r)
		cost += len(b) + 5
	}
	return cost
}

func record(i int, value string, keys int, secrets map[string]any) storedRecord {
	values := map[string]string{}
	for k := range keys {
		values[fmt.Sprintf("v%02d", k)] = value
	}
	return storedRecord{ID: fmt.Sprintf("%032x", i), Name: fmt.Sprintf("c%04d", i), Version: 1, Driver: coretest.ID,
		Values: values, Secrets: secrets}
}

// The list of saved connections is bounded by the store: never longer than
// what the connections count (see standalone's recordCost), so never longer
// than standalone.MaxStoreBytes, for the largest store within the bounds and
// for stores made past them up to what OpenStore opens, written with or
// without the escaping.
func TestTheListOfConnectionsIsBoundedByTheStore(t *testing.T) {
	lt := strings.Repeat("<", standalone.MaxValueBytes)
	for _, c := range []struct {
		name    string
		records func() []storedRecord
		raw     bool
	}{
		{"the largest within the bounds", func() []storedRecord {
			var out []storedRecord
			for i := range standalone.MaxSaved {
				out = append(out, record(i, lt, 10, map[string]any{}))
			}
			return out
		}, false},
		{"past the bounds, nearly what opens", func() []storedRecord {
			var out []storedRecord
			for i := range 260 {
				out = append(out, record(i, lt, 10, nil))
			}
			return out
		}, true},
		{"many small ones", func() []storedRecord {
			var out []storedRecord
			for i := range 44000 {
				out = append(out, record(i, "", 0, nil))
			}
			return out
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			first := newEnvAt(t, dir, nil)
			first.setUp()
			first.auth.EndAll()
			text := replaceConnections(t, dir, c.records(), c.raw)
			e := newEnvAt(t, dir, nil)
			e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
			rec := e.do("GET", "/api/v1/connections", nil)
			e.want(rec, http.StatusOK, "", nil)
			got, cost := rec.Body.Len(), e.auth.Store().Cost()
			t.Logf("the list: %d bytes; their text counts %d, the store %d; the bound %d", got, text, cost, standalone.MaxStoreBytes)
			if got > text || text > cost || cost > standalone.MaxStoreBytes {
				t.Fatalf("the list is %d bytes, their text counts %d, the store %d, the bound is %d", got, text, cost, standalone.MaxStoreBytes)
			}
			if got < text*9/10 || cost < standalone.MaxStoreBytes*3/4 {
				t.Fatalf("the list is %d bytes against %d counted, the store %d: the test does not come near the bound", got, text, cost)
			}
		})
	}
}

// A store that holds MaxSaved connections takes no new one: 409 store_full,
// with a message the page can show.
func TestANewConnectionInAFullStoreIsAConflict(t *testing.T) {
	dir := t.TempDir()
	first := newEnvAt(t, dir, nil)
	first.setUp()
	first.auth.EndAll()
	var records []storedRecord
	for i := range standalone.MaxSaved {
		records = append(records, record(i, "x", 1, nil))
	}
	replaceConnections(t, dir, records, false)
	e := newEnvAt(t, dir, nil)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	rec := e.do("POST", "/api/v1/connections", map[string]any{"name": "one more", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"},
		"secrets": map[string]string{"password": coretest.Password}})
	var out struct{ Error apiError }
	e.want(rec, http.StatusConflict, codeStoreFull, &out)
	if !strings.Contains(out.Error.Message, "200") {
		t.Fatalf("the message: %s", out.Error.Message)
	}
}

// --- the answers under way ------------------------------------------------

var waitRelation = map[string]any{"path": []string{"app"}, "kind": "table", "name": "wait"}

// At most maxAnswers answers whose size the data decide are under way at
// once: the next is refused at once with too_many_answers, while the small
// routes (the presence report, a console's status and stop, the drivers)
// still answer; a call that ends gives its place back.
func TestTheNinthLargeAnswerIsRefusedAndAnEndedOneGivesItsPlaceBack(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	console := e.console(id)
	base := "/api/v1/connections/" + id
	cancels := make([]context.CancelFunc, maxAnswers)
	done := make(chan int, maxAnswers)
	for i := range maxAnswers {
		ctx, cancel := context.WithCancel(context.Background())
		cancels[i] = cancel
		req := e.request("POST", base+"/read", map[string]any{"relation": waitRelation}).WithContext(ctx)
		go func() {
			e.send(req)
			done <- i
		}()
	}
	defer func() {
		for _, cancel := range cancels {
			cancel()
		}
	}()
	waitUntil(t, "eight reads under way", func() bool { return e.drv.Waiting() == maxAnswers })

	for _, path := range []string{"/api/v1/connections", base + "/activity"} {
		rec := e.do("GET", path, nil)
		var out struct{ Error apiError }
		e.want(rec, http.StatusTooManyRequests, codeTooManyAnswers, &out)
		if out.Error.RetryAfter == nil || rec.Header().Get("Retry-After") != "1" {
			t.Fatalf("no wait said: %s", rec.Body.String())
		}
	}
	e.want(e.do("POST", "/api/v1/presence", nil), http.StatusNoContent, "", nil)
	e.want(e.do("GET", console, nil), http.StatusOK, "", nil)
	e.want(e.do("POST", console+"/stop", nil), http.StatusNoContent, "", nil)
	e.want(e.do("GET", "/api/v1/drivers", nil), http.StatusOK, "", nil)

	// One ends (its request went away): its place is free again.
	cancels[3]()
	if got := <-done; got != 3 {
		t.Fatalf("read %d ended", got)
	}
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", nil)
	// Every one ends: every place is free.
	for _, cancel := range cancels {
		cancel()
	}
	for range maxAnswers - 1 {
		<-done
	}
	if n := len(e.srv.answers); n != 0 {
		t.Fatalf("%d places still taken", n)
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// serveSmall serves the env's server over TCP with small system buffers on
// its side of each connection, so that an answer of megabytes is still being
// written while a client does not read it.
func (e *env) serveSmall(wait, total time.Duration) string {
	e.t.Helper()
	e.srv.writeWait, e.srv.writeTotal = wait, total
	ts := httptest.NewUnstartedServer(e.srv)
	ts.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetWriteBuffer(32 << 10)
		}
		return ctx
	}
	ts.Start()
	e.t.Cleanup(ts.Close)
	_, p, _ := net.SplitHostPort(ts.Listener.Addr().String())
	e.srv.port = p
	return ts.Listener.Addr().String()
}

// stalledRead sends a read of the table "distinct" (an answer of about 16 MiB)
// over a connection of its own, reads the answer's head and stops reading.
func (e *env) stalledRead(addr, base string) net.Conn {
	e.t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = conn.Close() })
	_ = conn.(*net.TCPConn).SetReadBuffer(32 << 10)
	body := `{"relation":{"path":["app"],"kind":"table","name":"distinct"},"page_size":500}`
	fmt.Fprintf(conn, "POST %s/read HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nX-CDM-Request: 1\r\n"+
		"Origin: http://%s\r\n%s: %s\r\nCookie: %s=%s\r\nContent-Length: %d\r\n\r\n%s",
		base, addr, addr, PageKeyHeader, e.pageKey, standalone.SessionCookie, e.cookie, len(body), body)
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	status, err := bufio.NewReaderSize(conn, 512).ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 200") {
		e.t.Fatalf("the read: %q %v", status, err)
	}
	return conn
}

// An answer being written to a client that does not read it holds its place
// until the time for its next piece passes; then its connection is cut and the
// place is free again.
func TestAnAnswerWhoseReaderStopsGivesItsPlaceBackWhenCut(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	addr := e.serveSmall(500*time.Millisecond, time.Minute)
	start := time.Now()
	e.stalledRead(addr, base)
	time.Sleep(200 * time.Millisecond)
	if n := len(e.srv.answers); n != 1 {
		t.Fatalf("%d places taken while the answer is written", n)
	}
	waitUntil(t, "the place to be given back", func() bool { return len(e.srv.answers) == 0 })
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the place came back after %v", took)
	}
}

// While an answer is written, the values it was made from are no longer held:
// the program holds the encoded answer, once, not both (the seventh review
// measured about 34 MB a request). Here the answer is a page of the table
// "distinct", about 16 MiB of texts of their own, and its encoding about as
// much; the heap the program holds while the page is written, against before,
// is measured after a collection.
func TestAnAnswerBeingWrittenNoLongerHoldsItsValues(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	e.want(e.do("POST", base+"/open", nil), http.StatusOK, "", nil)
	addr := e.serveSmall(time.Minute, time.Minute)
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := heap()
	conn := e.stalledRead(addr, base)
	time.Sleep(300 * time.Millisecond)
	during := heap()
	if n := len(e.srv.answers); n != 1 {
		t.Fatalf("the answer is no longer being written (%d places taken): the test proves nothing", n)
	}
	_ = conn.Close()
	held := int64(during) - int64(before)
	const values = 16 << 20 // about what the page's texts take
	t.Logf("held while written: %.1f MiB", float64(held)/(1<<20))
	if held > values*3/2 {
		t.Fatalf("%d bytes held while the answer is written: the values are still held with it", held)
	}
	if held < values/2 {
		t.Fatalf("%d bytes held: the answer is not what the test means it to be", held)
	}
}

// Many requests of one sign-in at once never pass the bound, whatever their
// mix: every answer is either written or refused with too_many_answers, and
// no place is lost.
func TestManyRequestsAtOnceKeepTheBound(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := range 40 {
		req := e.request("GET", "/api/v1/connections", nil)
		if i%2 == 0 {
			req = e.request("POST", "/api/v1/connections/"+id+"/list", map[string]any{"path": []string{}})
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := e.send(req)
			mu.Lock()
			codes[rec.Code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	for code := range codes {
		if code != http.StatusOK && code != http.StatusTooManyRequests {
			t.Fatalf("answers: %v", codes)
		}
	}
	if n := len(e.srv.answers); n != 0 {
		t.Fatalf("%d places still taken: %v", n, codes)
	}
}

// The figures the memory arithmetic in server.go (the comment after
// maxAnswers) and the driver model's document rest on: eight answers under
// way at once, two minutes for each to be written. The refusal's message
// takes its number from maxAnswers. Changing either figure means changing
// that arithmetic and the document with it, and this test.
func TestTheAnswerBoundsAreTheDocumentedOnes(t *testing.T) {
	if maxAnswers != 8 {
		t.Fatalf("maxAnswers is %d; the memory arithmetic counts 8", maxAnswers)
	}
	e := newEnv(t, nil)
	if writeTotal != 2*time.Minute || e.srv.writeTotal != 2*time.Minute {
		t.Fatalf("an answer is written within %v (the program's own: %v); the memory arithmetic counts 2 minutes",
			writeTotal, e.srv.writeTotal)
	}
	rec := httptest.NewRecorder()
	fail(rec, errTooManyAnswers)
	if !strings.Contains(rec.Body.String(), `"8 answers`) {
		t.Fatalf("the refusal: %s", rec.Body.String())
	}
	source, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, figure := range []string{"8 × 16 MiB", "writeTotal (2 minutes)"} {
		if !strings.Contains(string(source), figure) {
			t.Fatalf("server.go's memory arithmetic no longer says %q", figure)
		}
	}
}
