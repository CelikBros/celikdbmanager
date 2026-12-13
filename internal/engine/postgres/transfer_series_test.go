package postgres

import (
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
)

// psql's restricted mode (\restrict), which the import rests on, came to
// every release series then kept in the minor versions of 14 August 2025:
// 17.6, 16.10, 15.14, 14.19 and 13.22 (CVE-2025-8714; "Release 16.10": "Add
// psql commands \restrict and \unrestrict"). The import's psql must also sign
// in under the driver's rule, which needs 16 (leastSignIn): so a psql of 16
// is new enough from 16.10 on, one of 17 from 17.6, one of a later series from
// its first, and one of 15 or older never, though 15.14 has the guard. A psql
// older than the server's own major version is not taken.
func TestPsqlIsNewEnoughByItsReleaseSeries(t *testing.T) {
	for _, c := range []struct {
		server  int
		version string
		want    bool
	}{
		{16, "16.9", false}, {16, "16.10", true}, {16, "16.13", true}, {16, "17.5", false}, {16, "17.6", true}, {16, "18.1", true},
		{16, "15.14", false}, {15, "15.14", false}, {15, "16.10", true}, {13, "16.10", true}, {13, "13.22", false},
		{17, "16.10", false}, {17, "17.6", true}, {17, "17.5", false}, {18, "17.12", false}, {18, "18.0", true},
	} {
		line := "psql (PostgreSQL) " + c.version + " (Ubuntu " + c.version + "-0ubuntu0.24.04.1)"
		if found, ok := transfer.Version(line, loadCheck(c.server)); ok != c.want || found != c.version {
			t.Errorf("server %d, psql %s: read %q, new enough %v, want %v", c.server, c.version, found, ok, c.want)
		}
	}
}
