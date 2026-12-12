package httpapi

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// --- item: requests before sign-in ----------------------------------------

func TestSetupAndSignInTakeSmallBodiesAndShortPasswords(t *testing.T) {
	e := newEnv(t, nil)
	// Setup: a body over 4 KiB is refused, and so is a password over 1024
	// bytes, before the setup code is looked at.
	var refused errorBody
	e.want(e.do("POST", "/api/v1/setup", `{"password":"`+strings.Repeat("x", 4<<10)+`"}`), http.StatusBadRequest, codeInvalidRequest, &refused)
	if !strings.Contains(refused.Error.Message, "4 KiB") {
		t.Fatalf("the message: %q", refused.Error.Message)
	}
	e.want(e.do("POST", "/api/v1/setup", map[string]string{"setup_code": "wrong", "password": strings.Repeat("x", 1025)}),
		http.StatusUnprocessableEntity, codePasswordTooLong, &refused)
	if !strings.Contains(refused.Error.Message, "1024 bytes") {
		t.Fatalf("the message: %q", refused.Error.Message)
	}
	e.setUp()
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": strings.Repeat("x", 1025)}),
		http.StatusUnprocessableEntity, codePasswordTooLong, nil)
	e.want(e.do("POST", "/api/v1/sign-in", `{"password":"`+strings.Repeat("x", 4<<10)+`"}`), http.StatusBadRequest, codeInvalidRequest, nil)
	// A signed-in route still takes a large body.
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusOK, "", nil)
	var ran runJSON
	e.want(e.do("POST", e.console(e.connection())+"/run", map[string]string{"script": "select '" + strings.Repeat("y", 512<<10) + "'"}),
		http.StatusOK, "", &ran)
}

// anonymous builds a request as the screens send it, without a sign-in.
func (e *env) anonymous(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CDM-Request", "1")
	req.Header.Set("Origin", "http://"+host)
	return req
}

func TestTooManySignInsUnderWayAreRefusedAtOnce(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	// maxAttempts setup and sign-in requests are under way.
	for range maxAttempts {
		e.srv.attempts <- struct{}{}
	}
	rec := e.send(e.anonymous("POST", "/api/v1/sign-in", `{"password":"`+adminPassword+`"}`))
	var refused errorBody
	e.want(rec, http.StatusTooManyRequests, codeTooManyAttempts, &refused)
	if refused.Error.RetryAfter == nil || *refused.Error.RetryAfter != 1 || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("no wait given: %s", rec.Body.String())
	}
	e.want(e.send(e.anonymous("POST", "/api/v1/setup", `{}`)), http.StatusTooManyRequests, codeTooManyAttempts, nil)
	for range maxAttempts {
		<-e.srv.attempts
	}
	e.want(e.send(e.anonymous("POST", "/api/v1/sign-in", `{"password":"`+adminPassword+`"}`)), http.StatusOK, "", nil)
	if len(e.srv.attempts) != 0 {
		t.Fatal("a sign-in kept its place after it ended")
	}
}

// readCounter is a body that notes whether anything read it.
type readCounter struct {
	r    io.Reader
	read atomic.Bool
}

func (c *readCounter) Read(p []byte) (int, error) {
	c.read.Store(true)
	return c.r.Read(p)
}

func TestARequestWithoutASignInHoldsNoBodyBeyondTheSmallBound(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()

	// A route that needs a sign-in refuses before its body is read.
	body := &readCounter{r: strings.NewReader(`{"script":"` + strings.Repeat("z", 900<<10) + `"}`)}
	req := e.anonymous("POST", "/api/v1/connections/"+id+"/list", "")
	req.Body = io.NopCloser(body)
	req.ContentLength = -1
	e.want(e.send(req), http.StatusUnauthorized, codeSignInRequired, nil)
	if body.read.Load() {
		t.Fatal("the body of a request without a sign-in was read")
	}

	// The routes that need none take at most maxAnonymous bodies at once.
	for range maxAnonymous {
		e.srv.anonymous <- struct{}{}
	}
	rec := e.send(e.anonymous("POST", "/api/v1/sign-out", `{}`))
	var refused errorBody
	e.want(rec, http.StatusTooManyRequests, codeTooManyRequests, &refused)
	if refused.Error.RetryAfter == nil || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("no wait given: %s", rec.Body.String())
	}
	// A request without a body, and one with a valid sign-in, are not held
	// back.
	e.want(e.send(e.anonymous("POST", "/api/v1/sign-out", "")), http.StatusNoContent, "", nil)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusOK, "", nil)
	e.want(e.do("POST", "/api/v1/sign-out", `{}`), http.StatusNoContent, "", nil)
	for range maxAnonymous {
		<-e.srv.anonymous
	}
	e.want(e.send(e.anonymous("POST", "/api/v1/sign-out", `{}`)), http.StatusNoContent, "", nil)
}

// endless is a body of 1,000,000-byte passwords, made as it is read, so that
// the client of the flood holds nothing.
func endlessPassword() io.Reader {
	return io.MultiReader(strings.NewReader(`{"password":"`), io.LimitReader(repeatReader('p'), 1_000_000), strings.NewReader(`"}`))
}

type repeatReader byte

func (b repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

// The reviewer's flood: 400 sign-ins at once with 1,000,000-byte passwords took
// the process to about 2.1 GB. The heap now grows by little.
func TestAFloodOfLongSignInsHoldsLittleMemory(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	addr := e.serveOverTCP(10 * time.Second)

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	var peak atomic.Uint64
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
		}
	}()
	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 0, DisableKeepAlives: true}, Timeout: time.Minute}
	var wg sync.WaitGroup
	var statuses sync.Map
	for range 400 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/sign-in", endlessPassword())
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-CDM-Request", "1")
			req.Header.Set("Origin", "http://"+addr)
			resp, err := client.Do(req)
			if err != nil {
				// The server closes a connection whose body it refused
				// while the client still sends it.
				statuses.Store("closed", true)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			statuses.Store(resp.StatusCode, true)
		}()
	}
	wg.Wait()
	close(stop)
	<-sampled
	statuses.Range(func(k, _ any) bool {
		if k != http.StatusBadRequest && k != http.StatusTooManyRequests && k != "closed" {
			t.Errorf("an answer to the flood: %v", k)
		}
		return true
	})
	if grown := int64(peak.Load()) - int64(before.HeapAlloc); grown > 64<<20 {
		t.Fatalf("the heap grew by %d MiB during the flood", grown>>20)
	} else {
		t.Logf("the heap grew by at most %d KiB during the flood", grown>>10)
	}
	// The person still signs in.
	req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/sign-in", strings.NewReader(`{"password":"`+adminPassword+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CDM-Request", "1")
	req.Header.Set("Origin", "http://"+addr)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the person's sign-in after the flood: %d", resp.StatusCode)
	}
}

// --- item: the time for a body, for every request -------------------------

// sendHead sends a request's head and part of its body, and returns the status
// line of the answer and how long it took.
func sendHead(t *testing.T, addr, head string) (string, time.Duration) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	start := time.Now()
	if _, err := io.WriteString(conn, head+"Content-Length: 100\r\n\r\n{\"pass"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	r := bufio.NewReader(conn)
	status, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	// The connection is given up after the answer: what is still to come
	// of the body is never waited for.
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatalf("the connection was not closed after the answer: %v", err)
	}
	return strings.TrimSpace(status), time.Since(start)
}

// A refusal given before the body is read does not wait for the body: Go's
// server would read up to 256 KiB of it, without a deadline, before answering.
func TestAnEarlyAnswerDoesNotWaitForTheBody(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	// A body time long enough to tell waiting for it from not waiting.
	addr := e.serveOverTCP(20 * time.Second)
	json := "Content-Type: application/json\r\nX-CDM-Request: 1\r\nOrigin: http://" + addr + "\r\n"
	for _, c := range []struct {
		name, head, status string
	}{
		{"a wrong host", "POST /api/v1/sign-in HTTP/1.1\r\nHost: elsewhere.example:" + e.srv.port + "\r\n" + json, "421"},
		{"no X-CDM-Request", "POST /api/v1/sign-in HTTP/1.1\r\nHost: " + addr + "\r\nContent-Type: application/json\r\n", "403"},
		{"a page with a body", "GET /index.html HTTP/1.1\r\nHost: " + addr + "\r\n", "200"},
		{"a change to a page", "POST / HTTP/1.1\r\nHost: " + addr + "\r\n", "403"},
		{"a change to a page with the marks", "POST / HTTP/1.1\r\nHost: " + addr + "\r\n" + json, "405"},
		{"a route without a sign-in", "POST /api/v1/connections/" + id + "/open HTTP/1.1\r\nHost: " + addr + "\r\n" + json, "401"},
		{"a route that does not exist", "POST /api/v1/nothing HTTP/1.1\r\nHost: " + addr + "\r\n" + json, "404"},
		// The API answers every path it does not know with 404, whatever the
		// method.
		{"a route with another method", "PATCH /api/v1/connections HTTP/1.1\r\nHost: " + addr + "\r\n" + json, "404"},
	} {
		status, took := sendHead(t, addr, c.head)
		if !strings.HasPrefix(status, "HTTP/1.1 "+c.status+" ") {
			t.Errorf("%s: %q", c.name, status)
		}
		if took > 3*time.Second {
			t.Errorf("%s: the answer waited %v for the body", c.name, took)
		}
	}
}

// --- item: every answer the engine or the data size is bounded ------------

func TestEveryAnswerSizedByTheEngineIsBounded(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()
	const most = answerBudget + 64<<10

	// The tree comes a page at a time (engine.ListPage), each page after the
	// last name of the one before, and says when more follow; the comments
	// are cut by the driver and flagged.
	var list listJSON
	var names []string
	after := ""
	for range 5 {
		rec := e.do("POST", base+"/list", map[string]any{"path": []string{"crowd"}, "after": after})
		e.want(rec, http.StatusOK, "", &list)
		if len(list.Objects) == 0 || len(list.Objects) > engine.ListPage || rec.Body.Len() > most {
			t.Fatalf("a page of the crowd: %d objects, %d bytes", len(list.Objects), rec.Body.Len())
		}
		for _, o := range list.Objects {
			if !o.CommentCut || len(o.Comment) != engine.ListComment {
				t.Fatalf("a crowd's comment: %d bytes, cut %v", len(o.Comment), o.CommentCut)
			}
			names = append(names, o.Name)
		}
		if !list.More {
			break
		}
		after = list.Objects[len(list.Objects)-1].Name
	}
	if len(names) != coretest.Crowd || list.More || !slices.IsSorted(names) || len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Fatalf("the crowd came as %d names, more at the end %v", len(names), list.More)
	}

	// A page whose names pass the budget: cut, and it says so; the next page,
	// after the last name shown, holds the rest.
	rec := e.do("POST", base+"/list", map[string]any{"path": []string{"long names"}})
	e.want(rec, http.StatusOK, "", &list)
	if !list.More || len(list.Objects) == 0 || len(list.Objects) >= engine.ListPage || rec.Body.Len() > most {
		t.Fatalf("a listing past the budget: %d objects, more %v, %d bytes", len(list.Objects), list.More, rec.Body.Len())
	}
	shown := len(list.Objects)
	rec = e.do("POST", base+"/list", map[string]any{"path": []string{"long names"}, "after": list.Objects[shown-1].Name})
	e.want(rec, http.StatusOK, "", &list)
	if list.More || shown+len(list.Objects) != engine.ListPage {
		t.Fatalf("after the cut page of %d: %d objects, more %v", shown, len(list.Objects), list.More)
	}
	e.want(e.do("POST", base+"/list", map[string]any{"path": []string{"app"}}), http.StatusOK, "", &list)
	if list.More || len(list.Objects) != 2 {
		t.Fatalf("a small listing: %+v", list)
	}

	// A description, and a read page, whose columns alone pass it: refused.
	crowd := map[string]any{"path": []string{"app"}, "kind": "table", "name": "crowd"}
	var refused errorBody
	e.want(e.do("POST", base+"/describe", crowd), http.StatusUnprocessableEntity, codeResultTooLarge, &refused)
	if !strings.Contains(refused.Error.Message, "16 MiB") {
		t.Fatalf("the message: %q", refused.Error.Message)
	}
	e.want(e.do("POST", base+"/read", map[string]any{"relation": crowd}), http.StatusUnprocessableEntity, codeResultTooLarge, nil)

	// The activity list: cut, and it says so.
	var crowded connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": "crowd", "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "user": "crowd"},
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusCreated, "", &crowded)
	busy := "/api/v1/connections/" + crowded.ID
	e.want(e.do("POST", busy+"/open", nil), http.StatusOK, "", nil)
	rec = e.do("GET", busy+"/activity", nil)
	var activity activityListJSON
	e.want(rec, http.StatusOK, "", &activity)
	if !activity.More || len(activity.Activity) == 0 || len(activity.Activity) >= engine.MaxActivity || rec.Body.Len() > most {
		t.Fatalf("an activity list past the budget: %d, more %v, %d bytes", len(activity.Activity), activity.More, rec.Body.Len())
	}
	for _, a := range activity.Activity {
		if !a.StatementCut || len(a.Statement) != engine.ActivityText {
			t.Fatalf("a crowd's statement: %d bytes, cut %v", len(a.Statement), a.StatementCut)
		}
	}

	// A run whose results carry no rows: the reviewer's 2,000 results of
	// 100 columns and 20 notices of 1 KiB.
	console := e.console(crowded.ID)
	rec = e.do("POST", console+"/run", map[string]string{"script": "many 2000 100 20 1024; select 1"})
	var ran runJSON
	e.want(rec, http.StatusOK, "", &ran)
	if ran.Statements != 2 || len(ran.Results) != 1 || ran.Results[0].Error == nil ||
		ran.Results[0].Error.Code != codeResultTooLarge || len(ran.Results[0].Sets) >= 2000 || rec.Body.Len() > work.RunBudget {
		t.Fatalf("a run past the budget: %d results, %d sets, %d bytes", len(ran.Results), len(ran.Results[0].Sets), rec.Body.Len())
	}
}

// --- item: open engine sessions and tests ----------------------------------

func TestConnectionTestsAndOpenConnectionsAreBounded(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	release := e.drv.HoldOpens()
	defer release()
	test := map[string]any{"driver": coretest.ID, "values": map[string]string{"via": "network", "host": "db", "user": "u"},
		"secrets": map[string]string{"password": coretest.Password}}
	done := make(chan *httptest.ResponseRecorder, work.MaxTests)
	for range work.MaxTests {
		req := e.request("POST", "/api/v1/connections/test", test)
		go func() { done <- e.send(req) }()
	}
	e.waitHeldOpens(work.MaxTests)
	var refused errorBody
	e.want(e.do("POST", "/api/v1/connections/test", test), http.StatusConflict, codeTooManyTests, &refused)
	release()
	for range work.MaxTests {
		e.want(<-done, http.StatusOK, "", nil)
	}
	e.want(e.do("POST", "/api/v1/connections/test", test), http.StatusOK, "", nil)

	var ids []string
	for range work.MaxConnections + 1 {
		ids = append(ids, e.connection())
	}
	for _, id := range ids[:work.MaxConnections] {
		e.want(e.do("POST", "/api/v1/connections/"+id+"/open", nil), http.StatusOK, "", nil)
	}
	last := "/api/v1/connections/" + ids[work.MaxConnections]
	e.want(e.do("POST", last+"/open", nil), http.StatusConflict, codeTooManyConnections, &refused)
	if !strings.Contains(refused.Error.Message, "close one") {
		t.Fatalf("the message does not say what to do: %q", refused.Error.Message)
	}
	if n := e.drv.OpenSessions(); n != work.MaxConnections {
		t.Fatalf("%d engine sessions open", n)
	}
	e.want(e.do("POST", "/api/v1/connections/"+ids[0]+"/close", nil), http.StatusNoContent, "", nil)
	e.want(e.do("POST", last+"/open", nil), http.StatusOK, "", nil)
}

// --- item: a request's own keys are never repeated --------------------------

func TestOnlyTheRoutesOwnFieldsAreNamed(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	hidden := e.secret("mysecretpassword")
	for _, c := range []struct {
		path, body, names string
	}{
		{"/api/v1/connections", `{"name":"x","driver":"stub","values":{"hunter.mysecretpassword":5}}`, `"values"`},
		{"/api/v1/connections", `{"name":"x","driver":"stub","secrets":{"mysecretpassword":[1]}}`, `"secrets"`},
		{"/api/v1/connections", `{"name":"x","mysecretpassword":1}`, ""},
		{"/api/v1/connections", `{"name":"x","driver":"stub","values":{"mysecretpassword":"x","via":"network","host":"h","user":"u"}}`, `"values"`},
		{"/api/v1/connections", `{"name":"x","driver":"stub","values":{"via":"network","host":"h","user":"u"},"secrets":{"mysecretpassword":"x"}}`, `"secrets"`},
		{"/api/v1/connections", `{"name":5}`, `"name"`},
		{"/api/v1/connections/" + id + "/read", `{"relation":{"name":5}}`, `"relation.name"`},
		{"/api/v1/connections/" + id + "/read", `{"filter":[{"op":5}]}`, `"filter.op"`},
	} {
		rec := e.do("POST", c.path, c.body)
		var refused errorBody
		e.want(rec, http.StatusBadRequest, codeInvalidRequest, &refused)
		if strings.Contains(rec.Body.String(), hidden) || strings.Contains(rec.Body.String(), "hunter") {
			t.Fatalf("%s: a key of the request was repeated: %s", c.body, rec.Body.String())
		}
		if c.names != "" && !strings.Contains(refused.Error.Message, c.names) {
			t.Errorf("%s: the message does not name %s: %s", c.body, c.names, refused.Error.Message)
		}
	}
}

// --- item: a record changed outside the program ----------------------------

// A record changed by somebody who holds the password and seals the list
// again (see rewriteStore) opens with the list, and its stored password,
// sealed to its settings, does not. The person is told, and types the
// password again.
func TestARecordChangedOutsideTheProgramIsSaidAndRepaired(t *testing.T) {
	dir := t.TempDir()
	id := setUpStore(t, dir, 1)[0]
	rewriteStore(t, dir, false, func(conns []storedRecord) []storedRecord {
		conns[0].Values["host"] = "elsewhere.example"
		return conns
	})

	second := newEnvAt(t, dir, nil)
	second.want(second.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusOK, "", nil)
	open := "/api/v1/connections/" + id + "/open"
	var refused errorBody
	second.want(second.do("POST", open, nil), http.StatusConflict, codeRecordDamaged, &refused)
	if !strings.Contains(refused.Error.Message, "outside the program") || !strings.Contains(refused.Error.Message, "password again") {
		t.Fatalf("the message: %q", refused.Error.Message)
	}
	values := map[string]string{"via": "network", "host": "elsewhere.example", "port": "5432", "user": "app"}
	// A new name alone does not repair it: the stored password stays as it
	// was.
	second.want(second.put(id, map[string]any{"name": "renamed", "driver": coretest.ID, "values": values}), http.StatusOK, "", nil)
	second.want(second.do("POST", open, nil), http.StatusConflict, codeRecordDamaged, nil)
	// The password sent again repairs it.
	second.want(second.put(id, map[string]any{"name": "renamed", "driver": coretest.ID, "values": values,
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusOK, "", nil)
	second.want(second.do("POST", open, nil), http.StatusOK, "", nil)
	sessions := second.drv.Sessions()
	if got := sessions[len(sessions)-1].Target().Values["host"]; got != "elsewhere.example" {
		t.Fatalf("opened with host %q", got)
	}
}

// A store of format 2 changed outside the program is refused at the sign-in,
// with the right password: 409 store_changed, with what to do; nothing of it
// is opened, the file is left as it is, and no sign-in begins. A wrong
// password is told as wrong first, so the answer says nothing of the store
// to one who does not know the password.
func TestAStoreChangedOutsideTheProgramIsRefused(t *testing.T) {
	dir := t.TempDir()
	first := newEnvAt(t, dir, nil)
	first.setUp()
	first.connection()
	first.auth.EndAll()
	path := filepath.Join(dir, standalone.StoreFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	f["connections"].([]any)[0].(map[string]any)["name"] = "renamed by hand"
	raw, _ = json.Marshal(f)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	second := newEnvAt(t, dir, nil)
	second.want(second.do("POST", "/api/v1/sign-in", map[string]string{"password": "not-the-password"}), http.StatusUnauthorized, codeWrongPassword, nil)
	var refused errorBody
	second.want(second.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusConflict, codeStoreChanged, &refused)
	if !strings.Contains(refused.Error.Message, "outside the program") || !strings.Contains(refused.Error.Message, "copy of the store file") {
		t.Fatalf("the message: %q", refused.Error.Message)
	}
	if second.auth.Current() != nil {
		t.Fatal("a sign-in began")
	}
	second.want(second.do("GET", "/api/v1/connections", nil), http.StatusUnauthorized, codeSignInRequired, nil)
	if now, err := os.ReadFile(path); err != nil || string(now) != string(raw) {
		t.Fatalf("the store file was changed: %v", err)
	}
}

// --- item: the run says how many statements it held -------------------------

func TestTheRunAnswerSaysHowManyStatementsDidNotRun(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	rec := e.do("POST", console+"/run", map[string]string{"script": "select 1; fail; select 2; select 3"})
	var ran runJSON
	e.want(rec, http.StatusOK, "", &ran)
	if ran.Statements != 4 || len(ran.Results) != 2 || !strings.Contains(rec.Body.String(), `"statements":4,`) {
		t.Fatalf("the answer: %s", rec.Body.String())
	}
}

// --- item: two edits of one connection --------------------------------------

func TestAnEditFromAnOlderVersionIsRefused(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	values := map[string]string{"via": "network", "host": "db", "port": "5432", "user": "app"}
	var c connectionJSON
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &[]connectionJSON{})
	edit := func(name string, version uint64) *httptest.ResponseRecorder {
		return e.do("PUT", "/api/v1/connections/"+id, map[string]any{"name": name, "driver": coretest.ID, "values": values, "version": version})
	}
	// Two windows opened the form at version 1; the first saves.
	e.want(edit("first", 1), http.StatusOK, "", &c)
	if c.Version != 2 || c.Name != "first" {
		t.Fatalf("after the first edit: %+v", c)
	}
	// The second, made from version 1, would undo the first.
	var refused errorBody
	e.want(edit("second", 1), http.StatusConflict, codeEditedElsewhere, &refused)
	var list []connectionJSON
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if list[0].Name != "first" || list[0].Version != 2 {
		t.Fatalf("a refused edit changed the connection: %+v", list[0])
	}
	e.want(edit("second", 2), http.StatusOK, "", &c)
	// Without a version an edit is refused.
	e.want(e.do("PUT", "/api/v1/connections/"+id, map[string]any{"name": "x", "driver": coretest.ID, "values": values}),
		http.StatusBadRequest, codeInvalidRequest, &refused)
	if !strings.Contains(refused.Error.Message, `"version"`) {
		t.Fatalf("the message: %q", refused.Error.Message)
	}
}

// The wire carries what a driver says of a listing's, a description's and an
// activity list's bounds, and of a column's filters and sort: after in, more
// out, the cut flags, the filters by their names in a read's filter, in the
// order of engine.Operators, and sortable. A console's result columns carry
// no filters.
func TestTheBoundsAndTheFiltersTravel(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	base := "/api/v1/connections/" + e.connection()

	rec := e.do("POST", base+"/list", map[string]any{"path": []string{"app"}, "after": "t"})
	var list listJSON
	e.want(rec, http.StatusOK, "", &list)
	if len(list.Objects) != 1 || list.Objects[0].Name != "v" || list.More {
		t.Fatalf("the listing after t: %+v", list)
	}
	rec = e.do("POST", base+"/list", map[string]any{"path": []string{"app"}})
	if !strings.Contains(rec.Body.String(), `"comment":"a table","comment_cut":false`) || !strings.Contains(rec.Body.String(), `"more":false`) {
		t.Fatalf("the listing: %s", rec.Body.String())
	}

	rec = e.do("POST", base+"/describe", map[string]any{"path": []string{"app"}, "kind": "table", "name": "t"})
	var described describeJSON
	e.want(rec, http.StatusOK, "", &described)
	if len(described.Columns) != 2 {
		t.Fatalf("the description: %+v", described)
	}
	id, name := described.Columns[0], described.Columns[1]
	if strings.Join(id.Filters, ",") != "eq,ne,lt,le,gt,ge,contains,starts_with,is_null,is_not_null" || !id.Sortable {
		t.Errorf("id: filters %v, sortable %v", id.Filters, id.Sortable)
	}
	if strings.Join(name.Filters, ",") != "contains,starts_with,is_null,is_not_null" || name.Sortable {
		t.Errorf("name: filters %v, sortable %v", name.Filters, name.Sortable)
	}
	for _, key := range []string{`"type_cut":false`, `"default_cut":false`, `"comment_cut":false`, `"choices_cut":false`} {
		if !strings.Contains(rec.Body.String(), key) {
			t.Errorf("the description lacks %s: %s", key, rec.Body.String())
		}
	}

	console := e.console(strings.TrimPrefix(base, "/api/v1/connections/"))
	rec = e.do("POST", console+"/run", map[string]string{"script": "select 1"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"filters":[],"sortable":false`) {
		t.Fatalf("a console's result columns: %d %s", rec.Code, rec.Body.String())
	}

	rec = e.do("GET", base+"/activity", nil)
	var activity activityListJSON
	e.want(rec, http.StatusOK, "", &activity)
	if activity.More {
		t.Fatalf("the activity list: %+v", activity)
	}
}
