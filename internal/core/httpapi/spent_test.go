package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// dropRan reports whether a console of the env's first session ran a drop.
func (e *env) dropRan() bool {
	for _, s := range e.drv.Sessions() {
		for _, k := range s.Consoles() {
			for _, st := range k.Ran() {
				if strings.HasPrefix(st, "drop") {
					return true
				}
			}
		}
	}
	return false
}

func (e *env) askToDrop(console string) string {
	e.t.Helper()
	var asked confirmation
	e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t"}), http.StatusConflict, codeConfirmationRequired, &asked)
	return asked.Confirmation
}

// The eighth review's steps: a confirmed run, stopped while its place is
// asked, answers stopped and runs nothing; the same script with the same
// token, sent again, is asked about again and runs nothing. The confirmation
// was spent by the run it was sent with.
func TestAConfirmationStoppedWhileItsPlaceIsAskedIsSpent(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	console := e.console(e.connection())
	token := e.askToDrop(console)
	release := e.drv.HoldPlace()
	defer release()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- e.send(e.request("POST", console+"/run", map[string]string{"script": "drop table t", "confirmation": token}))
	}()
	waitUntil(t, "the place to be asked", func() bool { return e.drv.HeldPlaces() == 1 })
	e.want(e.do("POST", console+"/stop", nil), http.StatusNoContent, "", nil)
	e.want(<-done, http.StatusUnprocessableEntity, string(engine.CodeStopped), nil)
	release()
	e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t", "confirmation": token}),
		http.StatusConflict, codeConfirmationRequired, nil)
	if e.dropRan() {
		t.Fatal("the drop ran with a spent confirmation")
	}
}

// A request refused before the console takes the run leaves its confirmation
// good: the server's own refusals (too many answers under way, a body it
// cannot read, an empty script). Each is followed by the same token, which
// then runs the script.
func TestARequestRefusedBeforeTheConsoleLeavesTheConfirmation(t *testing.T) {
	for _, c := range []struct {
		name   string
		refuse func(e *env, console, token string)
	}{
		{"too many answers under way", func(e *env, console, token string) {
			base := strings.Split(console, "/consoles/")[0]
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{}, maxAnswers)
			for range maxAnswers {
				req := e.request("POST", base+"/read", map[string]any{"relation": waitRelation}).WithContext(ctx)
				go func() {
					e.send(req)
					done <- struct{}{}
				}()
			}
			waitUntil(e.t, "eight reads under way", func() bool { return e.drv.Waiting() == maxAnswers })
			e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t", "confirmation": token}),
				http.StatusTooManyRequests, codeTooManyAnswers, nil)
			cancel()
			for range maxAnswers {
				<-done
			}
		}},
		{"a body it cannot read", func(e *env, console, token string) {
			e.want(e.do("POST", console+"/run", map[string]any{"script": "drop table t", "confirmation": token, "more": 1}),
				http.StatusBadRequest, codeInvalidRequest, nil)
		}},
		{"an empty script", func(e *env, console, token string) {
			e.want(e.do("POST", console+"/run", map[string]any{"script": "  ", "confirmation": token}),
				http.StatusBadRequest, codeInvalidRequest, nil)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.setUp()
			console := e.console(e.connection())
			token := e.askToDrop(console)
			c.refuse(e, console, token)
			if e.dropRan() {
				t.Fatal("the drop ran while refused")
			}
			e.want(e.do("POST", console+"/run", map[string]string{"script": "drop table t", "confirmation": token}), http.StatusOK, "", nil)
			if !e.dropRan() {
				t.Fatal("the confirmed drop did not run")
			}
		})
	}
}
