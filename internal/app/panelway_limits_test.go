package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
)

// The unit's memory is read from the unified hierarchy's cgroup, and only a
// number of bytes counts.
func TestTheUnitsMemoryIsReadFromItsCgroup(t *testing.T) {
	files := map[string]string{
		"/sys/fs/cgroup/system.slice/celikdbmanager-panel.service/memory.max": "268435456\n",
		"/sys/fs/cgroup/user.slice/memory.max":                                "max\n",
	}
	read := func(p string) ([]byte, error) {
		if v, ok := files[p]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("no such file")
	}
	for _, c := range []struct {
		cgroup string
		want   int64
		ok     bool
	}{
		{"0::/system.slice/celikdbmanager-panel.service\n", 256 << 20, true},
		{"12:memory:/x\n0::/system.slice/celikdbmanager-panel.service\n", 256 << 20, true},
		{"0::/user.slice\n", 0, false},
		{"0::/elsewhere\n", 0, false},
		{"0::/../etc\n", 0, false},
		{"1:name=systemd:/x\n", 0, false},
	} {
		got, ok := memoryOf(c.cgroup, read)
		if got != c.want || ok != c.ok {
			t.Fatalf("%q: %d %v", c.cgroup, got, ok)
		}
	}
}

// The panel way bounds the threads that run Go code unless the environment
// says otherwise.
func TestThePanelWayBoundsItsThreads(t *testing.T) {
	saved := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(saved) })
	runtime.GOMAXPROCS(panelMaxProcs + 3)
	if procs, _ := panelRuntime(func(k string) string {
		if k == "GOMEMLIMIT" {
			return "1GiB"
		}
		return ""
	}); procs != panelMaxProcs {
		t.Fatalf("%d threads", procs)
	}
	runtime.GOMAXPROCS(panelMaxProcs + 3)
	if procs, _ := panelRuntime(func(k string) string {
		if k == "GOMAXPROCS" || k == "GOMEMLIMIT" {
			return "7"
		}
		return ""
	}); procs != panelMaxProcs+3 {
		t.Fatalf("the environment's GOMAXPROCS was overridden: %d", procs)
	}
}

// The collector's limit the environment set (GOMEMLIMIT, which the runtime
// read at start) is the one reported; none is reported as 0.
func TestTheMemoryLimitReportedIsTheOneThatHolds(t *testing.T) {
	saved := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(saved) })
	env := func(k string) string {
		if k == "GOMEMLIMIT" {
			return "set"
		}
		return ""
	}
	debug.SetMemoryLimit(214748364)
	if _, limit := panelRuntime(env); limit != 214748364 {
		t.Fatalf("the environment's limit was reported as %d", limit)
	}
	debug.SetMemoryLimit(math.MaxInt64)
	if _, limit := panelRuntime(env); limit != 0 {
		t.Fatalf("no limit was reported as %d", limit)
	}
}

// The bound on large answers is 1 or 2, 2 when not given; the program runs with
// the one given, and the control API's about says it.
func TestTheBoundOnLargeAnswersIsOneOrTwo(t *testing.T) {
	for n, ok := range map[int]bool{-1: false, 0: false, 1: true, 2: true, 3: false, 8: false} {
		if err := CheckLargeAnswers(n); (err == nil) != ok {
			t.Errorf("%d: %v", n, err)
		}
	}
	if _, err := NewPanel(PanelConfig{AllowedUser: "1000", LargeAnswers: 3}); err == nil || !strings.Contains(err.Error(), "-large-answers must be 1 or 2") {
		t.Fatalf("a bound of three: %v", err)
	}
	for given, want := range map[int]int{0: 2, 1: 1, 2: 2} {
		a, err := newPanelApp(PanelConfig{LargeAnswers: given}, &panelSockets{http: newMemListener(), control: newMemListener(),
			httpWhere: "h", controlWhere: "c", allowed: panelUID, peerUID: fakePeerUID})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, control.PathAbout, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		a.controlServer.Handler.ServeHTTP(rec, req)
		var about struct {
			Limits struct {
				LargeAnswers int `json:"large_answers"`
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &about); err != nil || about.Limits.LargeAnswers != want || a.largeAnswers != want {
			t.Errorf("given %d: about %s, in force %d", given, rec.Body.String(), a.largeAnswers)
		}
		var said strings.Builder
		a.Announce(&said)
		if !strings.Contains(said.String(), fmt.Sprintf("bounds: %d answers that may be large at once", want)) {
			t.Errorf("given %d: %s", given, said.String())
		}
		a.api.Close()
	}
}
