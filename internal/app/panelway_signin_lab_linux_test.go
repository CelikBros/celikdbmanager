//go:build linux

package app

import (
	"os"
	"os/exec"
	"testing"
)

// The panel way signs in as a customer's database user, and refuses a user
// whose rights reach beyond its own databases (the drivers' rule, at
// registration). The lab's test user may make databases on PostgreSQL, so it
// is refused there; its plain user, which may not, signs in instead, into a
// database the cluster's administrator made for it, as the panel makes a
// customer's database. On MariaDB the lab's test user holds rights on its own
// databases only (the cdmtest_ ones) and signs in as it is.

// panelDatabase is the PostgreSQL database the administrator makes for the
// plain user; the engine case's scope names it.
const panelDatabase = "cdmtest_app"

// panelEngine is an engine case as the panel way signs in to it.
type panelEngine struct {
	engineCase
	password string
	// makes says whether the user makes and removes its database itself.
	makes bool
}

func plainUser() string { return os.Getenv("CDM_LAB_PLAIN_USER") }

// panelEngines are the engine cases of the panel way.
func panelEngines(t *testing.T, env map[string]string) []panelEngine {
	t.Helper()
	if plainUser() == "" || env["PLAIN_PASSWORD"] == "" {
		t.Fatal("the lab's plain user is not in the environment")
	}
	var out []panelEngine
	for _, e := range engines(env) {
		p := panelEngine{engineCase: e, password: env["PASSWORD"], makes: true}
		if e.driver == "postgresql" {
			values := make(map[string]string, len(e.values))
			for k, v := range e.values {
				values[k] = v
			}
			values["user"] = plainUser()
			p.values, p.password, p.makes = values, env["PLAIN_PASSWORD"], false
		}
		out = append(out, p)
	}
	return out
}

// asPostgres runs one statement on the lab's cluster as its administrator.
func asPostgres(t *testing.T, env map[string]string, statement string) {
	t.Helper()
	out, err := exec.Command("runuser", "-u", "postgres", "--", "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1",
		"-p", env["PG_PORT"], "-d", "postgres", "-c", statement).CombinedOutput()
	if err != nil {
		t.Fatalf("as the administrator: %v: %s", err, out)
	}
}

// makePanelDatabase makes the plain user's PostgreSQL database, and removes it
// when the test ends, also when it fails.
func makePanelDatabase(t *testing.T, env map[string]string) {
	t.Helper()
	drop := func() { asPostgres(t, env, "DROP DATABASE IF EXISTS "+panelDatabase+" WITH (FORCE)") }
	drop()
	t.Cleanup(drop)
	asPostgres(t, env, "CREATE DATABASE "+panelDatabase+" OWNER "+plainUser())
}
