package transfer

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// An import whose sign-in ends (the workspace is closed) or whose connection's
// open work is closed while its program runs asks the driver to stop what the
// program runs on the server, through the session the import holds, before
// the program is ended; the job says why it ended, or, when the stop could
// not be confirmed, not_stopped. A program that ended by itself before is not
// stopped.
func TestAnImportWhoseSignInEndsIsStoppedOnTheServer(t *testing.T) {
	block := func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, c := range []struct {
		name     string
		end      func(r *rig)
		stopFail bool
		code     string
	}{
		{"the sign-in ends", func(r *rig) { _ = r.ws.Close() }, false, CodeEnded},
		{"the connection is closed", func(r *rig) { r.ws.CloseConnection("app") }, false, CodeNotOpen},
		{"the stop fails", func(r *rig) { _ = r.ws.Close() }, true, string(engine.CodeNotStopped)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, Limits{})
			started := make(chan struct{})
			r.runner.Do = func(ctx context.Context, cmd engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error {
				close(started)
				return block(ctx, cmd, files, in, out, log)
			}
			if c.stopFail {
				r.drv.Transfers().SetStopAnswer(errors.New("the connection to the server was lost"))
			}
			info := r.ready("app", "CREATE TABLE a (b int);\n")
			if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("the program never started")
			}
			c.end(r)
			info = r.wait(info.ID, StateRunning)
			stops := r.drv.Transfers().Stops()
			imports := r.drv.Transfers().Imports()
			if len(stops) != 1 || stops[0].Nonce != imports[0].Nonce {
				t.Fatalf("stops %+v, imports %+v", stops, imports)
			}
			if info.State == StateDone || info.Failure == nil || info.Failure.Code != c.code {
				t.Fatalf("ended %s %+v", info.State, info.Failure)
			}
			if asked := strings.Contains(strings.Join(info.Log, "\n"), "the server was asked to end the import's statement"); asked == c.stopFail {
				t.Fatalf("the log %q", info.Log)
			}
		})
	}
	t.Run("the program had ended", func(t *testing.T) {
		r := newRig(t, Limits{})
		info := r.ready("app", "CREATE TABLE a (b int);\n")
		if _, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("app")); err != nil {
			t.Fatal(err)
		}
		r.wait(info.ID, StateRunning)
		_ = r.ws.Close()
		if stops := r.drv.Transfers().Stops(); len(stops) != 0 {
			t.Fatalf("stops %+v", stops)
		}
	})
}
