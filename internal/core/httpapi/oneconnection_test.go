package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// GET /connections/{id} answers one saved connection exactly as the list
// gives it: the same bytes as its entry in the list, no secret (only which
// secrets are set); not_found for one that is not there, or no longer. (One
// without a stored password: TestAConnectionStoredWithoutAPassword.)
func TestOneConnectionIsAnsweredAsTheListGivesIt(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	e.connection()
	var without connectionJSON
	e.want(e.do("POST", "/api/v1/connections", map[string]any{"name": `odd <name> & "quotes"`, "driver": coretest.ID,
		"values":  map[string]string{"via": "network", "host": "db", "port": "1", "user": "app"},
		"secrets": map[string]string{"password": coretest.Password}}), http.StatusCreated, "", &without)
	var list []json.RawMessage
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusOK, "", &list)
	if len(list) != 2 {
		t.Fatalf("%d connections listed", len(list))
	}
	for _, entry := range list {
		var c connectionJSON
		if err := json.Unmarshal(entry, &c); err != nil {
			t.Fatal(err)
		}
		rec := e.do("GET", "/api/v1/connections/"+c.ID, nil)
		e.want(rec, http.StatusOK, "", nil)
		if got := bytes.TrimSpace(rec.Body.Bytes()); !bytes.Equal(got, entry) {
			t.Fatalf("one connection:\n%s\nits entry in the list:\n%s", got, entry)
		}
		if strings.Contains(rec.Body.String(), coretest.Password) || strings.Contains(rec.Body.String(), `"secrets"`) {
			t.Fatalf("a secret in the answer: %s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"secrets_set":["password"]`) {
			t.Fatalf("which secrets are set: %s", rec.Body.String())
		}
	}
	e.want(e.do("GET", "/api/v1/connections/"+strings.Repeat("0", 32), nil), http.StatusNotFound, codeNotFound, nil)
	e.want(e.do("DELETE", "/api/v1/connections/"+without.ID, nil), http.StatusNoContent, "", nil)
	e.want(e.do("GET", "/api/v1/connections/"+without.ID, nil), http.StatusNotFound, codeNotFound, nil)
}

// One connection is refused as the list is, for every request the list
// refuses: without a sign-in, after the sign-out, without the page's key,
// from another host, before the setup.
func TestOneConnectionNeedsWhatTheListNeeds(t *testing.T) {
	e := newEnv(t, nil)
	before := e.do("GET", "/api/v1/connections/"+strings.Repeat("0", 32), nil)
	listBefore := e.do("GET", "/api/v1/connections", nil)
	if before.Code != listBefore.Code || before.Code < 400 || errorCode(before) != errorCode(listBefore) {
		t.Fatalf("before the setup: %d %s; the list: %d %s", before.Code, before.Body, listBefore.Code, listBefore.Body)
	}
	e.setUp()
	one := "/api/v1/connections/" + e.connection()
	for _, c := range []struct {
		name   string
		change func(r *http.Request)
	}{
		{"no cookie", func(r *http.Request) { r.Header.Del("Cookie") }},
		{"no page key", func(r *http.Request) { r.Header.Del(PageKeyHeader) }},
		{"another page key", func(r *http.Request) { r.Header.Set(PageKeyHeader, strings.Repeat("a", len(e.pageKey))) }},
		{"another host", func(r *http.Request) { r.Host = "example.test:" + port }},
	} {
		got, list := e.request("GET", one, nil), e.request("GET", "/api/v1/connections", nil)
		c.change(got)
		c.change(list)
		a, b := e.send(got), e.send(list)
		if a.Code != b.Code || a.Code < 400 || errorCode(a) != errorCode(b) {
			t.Fatalf("%s: one connection %d %s; the list %d %s", c.name, a.Code, a.Body, b.Code, b.Body)
		}
	}
	e.want(e.do("GET", one, nil), http.StatusOK, "", nil)
	e.want(e.do("POST", "/api/v1/sign-out", nil), http.StatusNoContent, "", nil)
	a, b := e.do("GET", one, nil), e.do("GET", "/api/v1/connections", nil)
	if a.Code != http.StatusUnauthorized || a.Code != b.Code || errorCode(a) != errorCode(b) {
		t.Fatalf("after the sign-out: one connection %d %s; the list %d %s", a.Code, a.Body, b.Code, b.Body)
	}
}

func errorCode(rec interface{ Result() *http.Response }) string {
	var body struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.NewDecoder(rec.Result().Body).Decode(&body)
	return body.Error.Code
}

// While maxAnswers large answers are under way, so that the list is refused
// with too_many_answers, one connection still answers: a page can reload the
// connection it shows.
func TestOneConnectionAnswersWhileEightLargeAnswersAreUnderWay(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	id := e.connection()
	e.holdAnswers("/api/v1/connections/" + id)
	e.want(e.do("GET", "/api/v1/connections", nil), http.StatusTooManyRequests, codeTooManyAnswers, nil)
	var c connectionJSON
	e.want(e.do("GET", "/api/v1/connections/"+id, nil), http.StatusOK, "", &c)
	if c.ID != id {
		t.Fatalf("the answer: %+v", c)
	}
}

// holdAnswers starts maxAnswers reads that wait in the engine, each holding a
// place among the answers under way, until the test ends.
func (e *env) holdAnswers(base string) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, maxAnswers)
	for range maxAnswers {
		req := e.request("POST", base+"/read", map[string]any{"relation": waitRelation}).WithContext(ctx)
		go func() {
			e.send(req)
			done <- struct{}{}
		}()
	}
	e.t.Cleanup(func() {
		cancel()
		for range maxAnswers {
			<-done
		}
	})
	waitUntil(e.t, "eight reads under way", func() bool { return len(e.srv.answers) == maxAnswers && e.drv.Waiting() == maxAnswers })
}

// A connection an older version stored past the bounds (a store that opens may
// hold one of up to its whole 16 MiB) makes an answer whose size its data
// decide: one connection, and opening it, then take a place among the answers
// under way, and are refused with too_many_answers when every place is taken.
// One within the bounds never does (TestOneConnectionAnswersWhileEight...).
func TestOneConnectionPastTheBoundsTakesAPlace(t *testing.T) {
	dir := t.TempDir()
	first := newEnvAt(t, dir, nil)
	first.setUp()
	small, large := first.connection(), first.connection()
	first.auth.EndAll()
	// The name is not bound to the sealed password, so it can be made long
	// by hand and the password still opens.
	name := strings.Repeat("<", 100<<10)
	path := filepath.Join(dir, standalone.StoreFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]json.RawMessage
	var conns []map[string]json.RawMessage
	if json.Unmarshal(data, &f) != nil || json.Unmarshal(f["connections"], &conns) != nil {
		t.Fatal("the store file")
	}
	for _, c := range conns {
		if string(c["id"]) == `"`+large+`"` {
			c["name"], _ = json.Marshal(name)
		}
	}
	f["connections"], _ = json.Marshal(conns)
	data, _ = json.Marshal(f)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	e := newEnvAt(t, dir, nil)
	e.want(e.do("POST", "/api/v1/sign-in", map[string]string{"password": adminPassword}), http.StatusNoContent, "", nil)
	var c connectionJSON
	e.want(e.do("GET", "/api/v1/connections/"+large, nil), http.StatusOK, "", &c)
	var opened openJSON
	e.want(e.do("POST", "/api/v1/connections/"+large+"/open", nil), http.StatusOK, "", &opened)
	if c.Name != name || opened.Connection == nil || opened.Connection.Name != name {
		t.Fatal("the long connection was not answered whole")
	}
	if n := len(e.srv.answers); n != 0 {
		t.Fatalf("%d places still taken", n)
	}
	e.holdAnswers("/api/v1/connections/" + small)
	e.want(e.do("GET", "/api/v1/connections/"+large, nil), http.StatusTooManyRequests, codeTooManyAnswers, nil)
	e.want(e.do("POST", "/api/v1/connections/"+large+"/open", nil), http.StatusTooManyRequests, codeTooManyAnswers, nil)
	e.want(e.do("GET", "/api/v1/connections/"+small, nil), http.StatusOK, "", nil)
	e.want(e.do("POST", "/api/v1/connections/"+small+"/open", nil), http.StatusOK, "", nil)
}

// connectionBound is never less than what writeJSON writes, for the texts
// encoding/json makes longest, and counts a connection saved within the
// bounds under smallConnection.
func TestConnectionBoundIsNeverShort(t *testing.T) {
	worst := []string{"", "a", "<", "\x01", "\xff", " ", `"`, "ş", strings.Repeat("<&>\x00", 300)}
	for _, id := range worst {
		for _, v := range worst {
			c := connectionJSON{ID: id, Name: v, Version: ^uint64(0), Driver: v,
				Values: map[string]string{v + "k": v, "x": id}, SecretsSet: []string{v, id}}
			rec := httptest.NewRecorder()
			writeJSON(rec, http.StatusOK, c)
			if got, bound := rec.Body.Len(), connectionBound(&c); got > bound {
				t.Fatalf("%q %q: written %d, counted %d", id, v, got, bound)
			}
		}
	}
	// A connection saved within the bounds holds at most MaxRecordBytes of
	// text (every byte of its texts is in its stored form at least once) in
	// at most MaxFields values and secrets: counted at most this.
	most := 128 + 6*standalone.MaxRecordBytes + 6*standalone.MaxFields
	if most > smallConnection {
		t.Fatalf("a connection within the bounds may count %d, more than %d", most, smallConnection)
	}
	values := map[string]string{}
	for i := range standalone.MaxFields - 1 {
		values[string(rune('a'+i%26))+string(rune('a'+i/26))] = ""
	}
	c := connectionJSON{ID: strings.Repeat("0", 32), Name: "n", Driver: "d", Values: values, SecretsSet: []string{"pw"}}
	c.Values["aa"] = strings.Repeat("<", standalone.MaxRecordBytes-32-1-1-2*standalone.MaxFields)
	if b := connectionBound(&c); b != most-3 {
		t.Fatalf("the largest connection within the bounds is counted %d, not %d", b, most-3)
	}
}
