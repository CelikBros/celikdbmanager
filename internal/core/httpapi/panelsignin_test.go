package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// A registration of the panel's way signs in to its database before it is
// answered, with the panel's options (its budget of connections, the refusal
// of a privileged user, the bound of a row), and the session it opened is the
// one the first request uses: no second sign-in.
func TestARegistrationSignsInAndTheFirstRequestUsesItsSession(t *testing.T) {
	e := newPanelEnv(t)
	one := e.add("app_one", "https://one.example", 15*time.Minute, time.Hour)
	two := e.add("app_two", "https://two.example", 15*time.Minute, time.Hour, func(r *panel.Registration) { r.Connections = 2 })
	if e.openSessions("app_one") != 1 || e.openSessions("app_two") != 1 || e.drv.Opens() != 2 {
		t.Fatalf("sessions at registration: %d, %d, %d opens", e.openSessions("app_one"), e.openSessions("app_two"), e.drv.Opens())
	}
	want := []engine.OpenOptions{
		{Connections: 1, Wait: engine.ConnectionWait, RefusePrivileged: true, MaxRow: PanelMaxRow, Databases: []string{"shop"}},
		{Connections: 2, Wait: engine.ConnectionWait, RefusePrivileged: true, MaxRow: PanelMaxRow, Databases: []string{"shop"}},
	}
	if got := e.drv.OpenOptions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("opened with %+v, want %+v", got, want)
	}
	e.want(e.do(one, "POST", one.conn+"/open", nil), http.StatusOK, "", nil)
	e.want(e.do(two, "POST", two.conn+"/open", nil), http.StatusOK, "", nil)
	if e.drv.Opens() != 2 {
		t.Fatalf("the first requests signed in again: %d opens", e.drv.Opens())
	}
}

// A registration whose sign-in fails registers nothing and leaves no session.
func TestARegistrationThatCannotSignInLeavesNothing(t *testing.T) {
	e := newPanelEnv(t)
	for _, user := range []string{coretest.PrivilegedUser, coretest.LimitedUser} {
		r := panel.Registration{
			Binding: make([]byte, panel.BindingSize), PanelSession: "ps", Account: "acct", Origin: "https://one.example",
			ReturnLink: "https://panel.example/", Language: "en", Idle: 15 * time.Minute, Life: time.Hour, Driver: coretest.ID,
			Values:  map[string]string{"via": "network", "host": "db", "port": "5432", "user": user},
			Secrets: map[string][]byte{"password": []byte(coretest.Password)}, Databases: []string{"shop"},
		}
		r.Binding[0] = 7
		_, err := e.reg.Register(r)
		var si *panel.SignInError
		if !errors.As(err, &si) {
			t.Fatalf("%s: %v", user, err)
		}
		if e.openSessions(user) != 0 || e.reg.About().Signins != 0 {
			t.Fatalf("%s: a refused registration left something", user)
		}
	}
}

// The HTTP side says a sign-in's busy connections and a refused connection in
// their own codes and statuses: connection_busy is a conflict with the present
// state (409), with what holds the connections; connection_limit is a service
// unavailable for now (503); privileged_user names the rights. Details are
// only stable words.
func TestTheBudgetsCodesHaveTheirAnswers(t *testing.T) {
	for _, c := range []struct {
		err     *engine.Error
		status  int
		details []string
	}{
		{&engine.Error{Code: engine.CodeConnectionBusy, Message: "busy", Position: -1,
			Details: []string{engine.DetailConsoleTransaction, "Not A Word", engine.DetailRequest}},
			http.StatusConflict, []string{engine.DetailConsoleTransaction, engine.DetailRequest}},
		{&engine.Error{Code: engine.CodeConnectionLimit, Message: "limit", State: "53300", Position: -1}, http.StatusServiceUnavailable, nil},
		{&engine.Error{Code: engine.CodePrivileged, Message: "rights", Position: -1, Details: []string{"superuser"}},
			http.StatusUnprocessableEntity, []string{"superuser"}},
		{&engine.Error{Code: engine.CodeDatabaseNotListed, Message: "not listed", Position: -1}, http.StatusForbidden, nil},
		{engine.ReadWrote("refused", "25006"), http.StatusUnprocessableEntity, []string{engine.DetailReadWrote}},
		{&engine.Error{Code: engine.CodeStatement, Message: "a mistake", State: "42601", Position: -1}, http.StatusUnprocessableEntity, nil},
	} {
		rec := httptest.NewRecorder()
		fail(rec, c.err)
		var body struct{ Error apiError }
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if rec.Code != c.status || body.Error.Code != string(c.err.Code) || body.Error.Message != c.err.Message ||
			!slices.Equal(body.Error.Details, c.details) || body.Error.State != c.err.State {
			t.Fatalf("%s: %d %s", c.err.Code, rec.Code, rec.Body.String())
		}
	}
	// A statement's error inside a run's answer carries its details as well.
	if e := statementError(engine.ReadWrote("refused", "25006")); !slices.Equal(e.Details, []string{engine.DetailReadWrote}) {
		t.Fatalf("a read that wrote, inside a run's answer: %+v", e)
	}
	if e := statementError(&engine.Error{Code: engine.CodeStatement, Message: "a mistake", Position: -1}); e.Details != nil {
		t.Fatalf("a plain mistake, inside a run's answer: %+v", e)
	}
}

// MaxAnswers bounds the large answers under way; AnswerWait makes one more
// wait for a place, for at most that long, instead of being refused at once;
// the refusal says the bound that holds.
func TestTheAnswersBoundAndItsWait(t *testing.T) {
	s := &Server{answers: make(chan struct{}, answersOf(Options{MaxAnswers: 2}))}
	if cap(s.answers) != 2 || answersOf(Options{}) != maxAnswers {
		t.Fatal("the bound of the answers")
	}
	ctx := context.Background()
	if !s.takeAnswer(ctx) || !s.takeAnswer(ctx) || s.takeAnswer(ctx) {
		t.Fatal("two places, then none, without a wait")
	}
	s.answerWait = time.Second
	go func() {
		time.Sleep(100 * time.Millisecond)
		<-s.answers
	}()
	if !s.takeAnswer(ctx) {
		t.Fatal("a place given back within the wait was not taken")
	}
	s.answerWait = 50 * time.Millisecond
	start := time.Now()
	if s.takeAnswer(ctx) || time.Since(start) < 50*time.Millisecond {
		t.Fatal("the wait")
	}
	rec := httptest.NewRecorder()
	fail(rec, s.answersFull())
	var body struct{ Error apiError }
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusTooManyRequests || body.Error.Code != codeTooManyAnswers || body.Error.Message[:2] != "2 " {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
