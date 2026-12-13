//go:build linux

package app

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The panel way carries no export and no import (httpapi's transferOptions):
// on the real system, against the real engines, every transfer route answers
// not_supported for a live sign-in, the forms offer nothing, and the opened
// connection's features offer neither; the program writes nothing and starts
// no client program (checked by the test that runs the flow, at HOLDING:
// checkThePanelWayWroteNothing).

// checkThePanelWayRefusesTransfers asks each transfer route of the sign-in's
// connection id, whose database is scope's first name, as the screens would.
func checkThePanelWayRefusesTransfers(t *testing.T, b *browser, id string, scope []string) {
	t.Helper()
	conn := "/api/v1/connections/" + id
	var forms struct{ Offered bool }
	b.must("GET", "/api/v1/transfers/forms", nil, http.StatusOK, &forms)
	if forms.Offered {
		t.Fatal("the panel way's forms offer transfers")
	}
	var opened struct {
		Features []struct{ ID, Support string }
	}
	b.must("POST", conn+"/open", nil, http.StatusOK, &opened)
	seen := 0
	for _, f := range opened.Features {
		if f.ID == string(engine.TransferExport) || f.ID == string(engine.TransferImport) {
			seen++
			if f.Support != "not_supported" {
				t.Fatalf("the panel way offers %s: %+v", f.ID, f)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("the opened connection answers %d of the two transfer features", seen)
	}
	jid := strings.Repeat("a", 32)
	database := scope[:1]
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", conn + "/exports", map[string]any{"path": database}},
		{"POST", conn + "/imports", map[string]any{"path": database}},
		{"GET", "/api/v1/transfers", nil},
		{"GET", "/api/v1/transfers/" + jid, nil},
		{"GET", "/api/v1/transfers/" + jid + "/file", nil},
		{"POST", "/api/v1/transfers/" + jid + "/run", map[string]string{"confirmation": "x"}},
		{"POST", "/api/v1/transfers/" + jid + "/cancel", map[string]any{}},
		{"DELETE", "/api/v1/transfers/" + jid, nil},
	} {
		status, body := b.call(r.method, r.path, r.body)
		if status != http.StatusUnprocessableEntity || errorCode(body) != "not_supported" {
			t.Fatalf("%s %s in the panel way: %d %s", r.method, r.path, status, body)
		}
	}
	file := "CREATE TABLE refused (n int);\n"
	req, err := http.NewRequest(http.MethodPut, b.base+"/api/v1/transfers/"+jid+"/file", strings.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-CDM-Request", "1")
	req.Header.Set("Origin", b.base)
	resp, err := b.client.Do(req)
	if err != nil {
		t.Fatalf("a file sent in the panel way: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	b.mu.Lock()
	b.bodies = append(b.bodies, string(body))
	b.mu.Unlock()
	if resp.StatusCode != http.StatusUnprocessableEntity || errorCode(body) != "not_supported" {
		t.Fatalf("a file sent in the panel way: %d %s", resp.StatusCode, body)
	}
}

// errorCode is the code of an error answer, or "".
func errorCode(body []byte) string {
	var out struct {
		Error struct{ Code string }
	}
	_ = json.Unmarshal(body, &out)
	return out.Error.Code
}

// checkThePanelWayWroteNothing checks, while the program of the panel way
// runs under the account acct as the process pid, after its flow asked every
// transfer route, that the account owns no file on any file system the
// program may write to but those it was given (keep: its socket folder and
// sockets), and that the account runs no process but the program: no client
// program was started, and nothing was left.
func checkThePanelWayWroteNothing(t *testing.T, acct *labAccount, pid int, keep ...string) {
	t.Helper()
	uid := strconv.Itoa(int(acct.uid))
	args := []string{}
	for _, dir := range []string{"/", "/tmp", "/var/tmp", "/dev/shm", "/run"} {
		if _, err := os.Stat(dir); err == nil {
			args = append(args, dir)
		}
	}
	out, err := exec.Command("find", append(args, "-xdev", "-uid", uid, "-print")...).Output()
	if err != nil {
		t.Fatalf("find: %v %s", err, out)
	}
	for _, f := range strings.Fields(string(out)) {
		if !slices.Contains(keep, f) {
			t.Fatalf("the program of the panel way wrote %s", f)
		}
	}
	out, _ = exec.Command("pgrep", "-u", uid).Output()
	if got := strings.Fields(string(out)); !slices.Equal(got, []string{strconv.Itoa(pid)}) {
		t.Fatalf("the program's account runs %q, want the program alone (%d)", got, pid)
	}
}
