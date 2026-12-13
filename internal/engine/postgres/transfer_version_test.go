package postgres

import (
	"context"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// An export of a server whose version the session could not read is refused
// before anything is asked of the server: the least pg_dump that can export it
// cannot be told, and a check that cannot tell refuses. A version that starts
// with its major number passes the check (and goes on to the server, which
// here is not there). The least itself on a real server is pinned by
// TestTransferShapeOfEachChoice.
func TestAnExportOfAServerOfUnknownVersionIsRefused(t *testing.T) {
	ctx := context.Background()
	export := func(version string) error {
		s := newSession(settings{host: "/nonexistent-cdm", port: 5432, user: "u", password: engine.NewSecret("p")})
		defer s.Close()
		s.server.Version = version
		_, err := s.Export(ctx, engine.ExportRequest{Database: engine.Path{"d"}, Content: engine.ContentBoth})
		s.mu.Lock()
		defer s.mu.Unlock()
		if version == "" || version[0] < '1' || version[0] > '9' {
			if len(s.pools) != 0 {
				t.Errorf("%q: a pool was made", version)
			}
		}
		return err
	}
	for _, v := range []string{"", "devel", "(unknown) 17.12", "0.1"} {
		if err := export(v); err != errVersionUnknown {
			t.Errorf("version %q: %v, want the refusal of an unknown version", v, err)
		}
	}
	if err := export("17.12 (Debian 17.12-1)"); err == nil || err == errVersionUnknown {
		t.Errorf("a version that names its major: %v", err)
	}
	if engine.CodeOf(errVersionUnknown) != engine.CodeNotSupported {
		t.Errorf("the refusal's code: %v", errVersionUnknown)
	}
}

// The least pg_dump is the server's major version and never older than 16:
// an older libpq does not read PGREQUIREAUTH, so its program would take a
// sign-in the session refuses (the password in clear over a connection that is
// not protected, or no password at all).
func TestAnExportsProgramSignsInUnderTheSessionsRule(t *testing.T) {
	for major, want := range map[int]int{13: 16, 14: 16, 15: 16, 16: 16, 17: 17, 18: 18} {
		if got := leastDump(major); len(got) != 1 || got[0] != want {
			t.Errorf("server %d: least pg_dump %v, want %d", major, got, want)
		}
	}
	if leastLoad[0] < leastSignIn {
		t.Errorf("the least psql %v is older than %d", leastLoad, leastSignIn)
	}
}

// A stop whose client session did not end says that what it runs runs on
// (not_stopped), never that it was stopped or that a time limit stopped it.
func TestAStopThatDidNotEndTheClientSaysSo(t *testing.T) {
	if engine.CodeOf(errImportRunsOn) != engine.CodeNotStopped || errImportRunsOn.Message == "" {
		t.Errorf("the answer of a stop that did not end the client: %v", errImportRunsOn)
	}
}
