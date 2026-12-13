package drivers_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// An import whose sign-in ends (the workspace is closed, as when the person's
// sign-in ends) or whose connection's open work is closed while its statement
// runs leaves nothing running on the server once the job has ended: the
// statement is stopped through the session the import holds before the
// client is ended. The job says why it ended. (Without the stop, the client
// killed alone leaves the statement running: the control of
// TestAStoppedImportLeavesNothingRunningOnTheServer.)
func TestAnImportWhoseSignInEndsLeavesNothingRunningOnTheServer(t *testing.T) {
	env := transferLab(t)
	for _, engineID := range []string{"postgresql", "mariadb"} {
		t.Run(engineID, func(t *testing.T) {
			file, running := sleepers[engineID][0], sleepers[engineID][1]
			imp := newImporter(t, env, engineID)
			db := "cdmtest_end_" + randomText()
			ask := func() string { return labAsk(t, env, engineID, "", fmt.Sprintf(running, imp.user)) }
			for _, how := range []string{"the sign-in ends", "the connection is closed"} {
				imp.database(t, db)
				r := newTransferRig(t, nil, map[string]login{"imp": imp.login(true), "imp-tcp": imp.login(true)})
				if engineID == "mariadb" && mariaRefusedUnverified(t, r, "imp-tcp", db) {
					r.logins["imp"] = imp.login(false)
				}
				info := r.upload("imp", engine.Path{db}, strings.NewReader(file))
				if info.State != transfer.StateReady {
					t.Fatalf("%s: not ready: %s %+v %+v", how, info.State, info.Failure, info.Inspection)
				}
				info, err := r.m.Run(context.Background(), info.ID, info.Confirmation, r.open("imp"))
				if err != nil {
					t.Fatal(err)
				}
				waitFor(t, how+": the statement on the server", 30*time.Second, ask, "1")
				want := transfer.CodeEnded
				if how == "the sign-in ends" {
					_ = r.ws.Close()
				} else {
					r.ws.CloseConnection("imp")
					want = transfer.CodeNotOpen
				}
				info = r.wait(info.ID, transfer.StateRunning, time.Minute)
				got := ask()
				t.Logf("%s: the job ended %s %+v; %s statements of it run on the server; log %q", how, info.State, info.Failure, got, info.Log)
				if info.State == transfer.StateDone || info.Failure == nil || info.Failure.Code != want {
					t.Errorf("%s: the job ended %s %+v", how, info.State, info.Failure)
				}
				if got != "0" {
					t.Errorf("%s: %s statements of the import still run on the server after the job ended", how, got)
					endSessions(t, env, engineID, imp.user)
					waitFor(t, "the administrator's end of the statement", 30*time.Second, ask, "0")
				}
				r.noFiles()
			}
		})
	}
}
