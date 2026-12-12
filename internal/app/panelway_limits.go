package app

import (
	"fmt"
	"math"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// The panel way's own bounds. The units of release/systemd start ONE
// instance of the program under a service unit with 256 MiB of memory, no
// swap and 64 tasks (celikdbmanager-panel.service), and every sign-in
// registered with that instance shares its process, its account, these limits
// and its memory: the bounds are sized for one customer. A hosting service
// with several customers runs one instance per customer, from copies of the
// three units with names and paths of their own, so that the kernel stands
// between customers (release/RELEASE.md, "One instance"). The bounds the
// stand-alone way keeps for one person's computer do not fit:
//
//   - panelAnswers: at most two answers whose size the data decide are made
//     or written at once (httpapi.Options.MaxAnswers; the stand-alone way
//     keeps eight), at most 2 × 72 MiB at the instant both end their encoding
//     (httpapi's server.go and answers.go); the panel may lower it to one
//     (-large-answers, PanelConfig.LargeAnswers), never raise it, since the
//     memory is measured for two; one more waits for a place at most
//     panelAnswerWait before it is refused with too_many_answers, so that
//     several sign-ins asking at once are answered in turn rather than
//     refused;
//   - each sign-in takes at most 16 MiB of one row from the database server
//     (httpapi.PanelMaxRow), and holds at most two connections;
//   - panelHTTPConnections connections to the HTTP socket at once (the
//     stand-alone way keeps MaxConnections, 128), each with a head of at
//     most panelMaxHeaderBytes (the stand-alone way's 1 MiB is for the
//     cookies a browser sends to 127.0.0.1 from every port; here the panel's
//     door stands in front, on an origin of the sign-in's own), and a body of
//     at most the API's 1 MiB;
//   - at most panelMaxProcs threads run Go code at once (GOMAXPROCS), unless
//     the environment says otherwise: on a machine of many processors the
//     runtime would otherwise start a thread for each, past the unit's 64
//     tasks;
//   - the collector's soft limit (GOMEMLIMIT) is three quarters of the
//     memory the service manager gives the unit (cgroup v2 memory.max),
//     unless the environment says otherwise, so that the heap is collected
//     before the unit's limit is near.
//
// Measured under the unit's limits in the lab: release/lab/panel-service-check.sh
// (load), whose figures release/RELEASE.md reports.
const (
	panelAnswers         = 2
	panelAnswersLeast    = 1
	panelAnswerWait      = 30 * time.Second
	panelHTTPConnections = 32
	panelMaxHeaderBytes  = 64 << 10
	panelMaxProcs        = 4
)

// panelRuntime sets the runtime's bounds for the panel way (see above) and
// returns what holds: the threads that run Go code at once and the
// collector's soft limit in bytes, the one set here or the environment's
// GOMEMLIMIT (0 when there is none).
func panelRuntime(getenv func(string) string) (procs int, memoryLimit int64) {
	if getenv("GOMAXPROCS") == "" && runtime.GOMAXPROCS(0) > panelMaxProcs {
		runtime.GOMAXPROCS(panelMaxProcs)
	}
	if getenv("GOMEMLIMIT") == "" {
		if limit, ok := unitMemory(); ok {
			debug.SetMemoryLimit(limit / 4 * 3)
		}
	}
	// A negative value only reads the limit that holds (runtime/debug,
	// SetMemoryLimit); math.MaxInt64 is the runtime's "no limit".
	if l := debug.SetMemoryLimit(-1); l != math.MaxInt64 {
		memoryLimit = l
	}
	return runtime.GOMAXPROCS(0), memoryLimit
}

// memoryOf finds the unified hierarchy's line in a /proc/self/cgroup text and
// reads that cgroup's memory.max with read.
func memoryOf(cgroup string, read func(string) ([]byte, error)) (int64, bool) {
	for _, line := range strings.Split(cgroup, "\n") {
		path, ok := strings.CutPrefix(line, "0::")
		if !ok || !strings.HasPrefix(path, "/") || strings.Contains(path, "..") {
			continue
		}
		raw, err := read("/sys/fs/cgroup" + strings.TrimSuffix(path, "/") + "/memory.max")
		if err != nil {
			return 0, false
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || n <= 0 {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

// CheckLargeAnswers refuses a bound on large answers other than 1 or 2
// (panelAnswersLeast, panelAnswers), in words for the person who starts the
// program.
func CheckLargeAnswers(n int) error {
	if n < panelAnswersLeast || n > panelAnswers {
		return fmt.Errorf("-large-answers must be %d or %d, the answers that may be large at once: the panel way's memory is measured for %d and no more", panelAnswersLeast, panelAnswers, panelAnswers)
	}
	return nil
}
