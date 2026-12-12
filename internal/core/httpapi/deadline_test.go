package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// deadlineRecorder is a response writer that notes every read deadline the
// handler sets on its connection (http.ResponseController reaches it through
// the server's recorder). It lets a test see the deadlines themselves, rather
// than what Go's server does with them: Go's server clears a read deadline
// itself once a body has been read (net/http's connReader.startBackgroundRead,
// as of Go 1.27.1), so no test through a real connection can tell whether the
// program clears it.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	mu        sync.Mutex
	deadlines []time.Time
}

func (d *deadlineRecorder) SetReadDeadline(t time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deadlines = append(d.deadlines, t)
	return nil
}

func (e *env) sendNoting(req *http.Request) *deadlineRecorder {
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	e.srv.ServeHTTP(rec, req)
	return rec
}

// Once a body is in, the time limit for reading it is taken away before the
// handler runs: a deadline left on the connection would end a console run
// that is still within its own limits. A body that is refused keeps a deadline
// that has passed; a request without a body gets none.
func TestTheBodyDeadlineIsTakenAwayOnceTheBodyIsIn(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	start := time.Now()
	rec := e.sendNoting(e.request("POST", "/api/v1/sign-in", map[string]string{"password": "a wrong password"}))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the sign-in: %d %s", rec.Code, rec.Body.String())
	}
	if len(rec.deadlines) != 2 || rec.deadlines[0].Before(start.Add(bodyTimeout)) || !rec.deadlines[1].IsZero() {
		t.Fatalf("the deadlines set for a body that came in: %v", rec.deadlines)
	}

	rec = e.sendNoting(e.request("POST", "/api/v1/sign-in", `{"password": "`+strings.Repeat("x", smallBody)+`"}`))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "larger than") {
		t.Fatalf("a body too large: %d %s", rec.Code, rec.Body.String())
	}
	if n := len(rec.deadlines); n == 0 || rec.deadlines[n-1].IsZero() || rec.deadlines[n-1].After(time.Now()) {
		t.Fatalf("the deadlines set for a body refused: %v", rec.deadlines)
	}

	rec = e.sendNoting(e.request("GET", "/api/v1/state", nil))
	if rec.Code != http.StatusOK || len(rec.deadlines) != 0 {
		t.Fatalf("a request without a body: %d, deadlines %v", rec.Code, rec.deadlines)
	}
}
