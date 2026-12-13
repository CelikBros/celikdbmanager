package main

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The release's own statement of what its service unit does to export and
// import. The unit lets nothing be executed but the program itself
// (NoExecPaths=/ with ExecPaths= naming the program), so the engines' client
// programs, which are installed on the machine, cannot be started under it.
// The program must say exactly that: an export is refused with 422
// client_blocked naming the client program and no fix; an import fails with
// that code, as its job's error, once its file is inspected. No client may
// have run (the job's log is empty and the import's table is not there), no
// job may be left working, nothing may be left in the data folder, and the
// service may hold no file in memory. The day the unit lets the client
// programs start, this check fails, and is changed on purpose.
//
// The last two cannot fail as the check stands. Both refusals come from the
// question that asks the client program its version, which is handed no
// command file, so the run itself is never reached and no file is ever made
// for it. They are kept as guards for the day a refusal comes from the run
// itself; today they hold trivially.

// importAccount is the name of the account, and of its database, that each
// engine gets for the import: an import runs only as an account whose rights
// are its own database's, which the lab's test user is not.
// service-check.sh removes both, also when this check fails.
const importAccount = "cdmtest_svc_import"

// markerTable is what the import's file makes; it must not exist afterwards.
const markerTable = "cdm_blocked_marker"

// blockedWords begin what the program says of a client program the system
// did not let it start.
func blockedWords(program string) string {
	return "the program " + program + " is on this computer, but the system did not let this tool start it"
}

type jobView struct {
	ID    string   `json:"id"`
	State string   `json:"state"`
	Log   []string `json:"log"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Fix     string `json:"fix"`
		Program string `json:"program"`
	} `json:"error"`
}

func (c *client) transfersRefused(env map[string]string, dataDir string, pid int) {
	if pid <= 0 {
		fail("the transfers' check needs the service's process (-pid)")
	}
	pw := make([]byte, 32)
	_, _ = rand.Read(pw)
	password := hex.EncodeToString(pw)
	c.secrets = append(c.secrets, password)
	makeImportAccounts(env, password)

	cases := []struct {
		name, driver, dump, load string
		values                   map[string]string
	}{
		{"PostgreSQL", "postgresql", "pg_dump", "psql", map[string]string{"via": "network", "host": env["PG_HOST"],
			"port": env["PG_PORT"], "tls": "encrypt", "user": importAccount, "database": "postgres"}},
		{"MariaDB", "mariadb", "mariadb-dump", "mariadb", map[string]string{"via": "socket", "socket": env["MARIADB_SOCKET"],
			"user": importAccount}},
	}
	for _, tc := range cases {
		var saved struct{ ID string }
		c.must("POST", "/api/v1/connections", map[string]any{"name": tc.name + " import account", "driver": tc.driver,
			"values": tc.values, "secrets": map[string]string{"password": password}}, http.StatusCreated, &saved)
		before := folder(dataDir)

		// The export: refused at its start, before any job is kept.
		got, data := c.call("POST", "/api/v1/connections/"+saved.ID+"/exports", map[string]any{"path": []string{importAccount}})
		refusal := blockedRefusal(tc.name+" export", got, data, tc.dump)

		// The import: its job fails once its file is inspected.
		var job jobView
		c.must("POST", "/api/v1/connections/"+saved.ID+"/imports", map[string]any{"path": []string{importAccount}},
			http.StatusCreated, &job)
		file := "CREATE TABLE " + markerTable + " (a integer);\n"
		if got, data := c.send("PUT", "/api/v1/transfers/"+job.ID+"/file", "application/octet-stream", strings.NewReader(file)); got != http.StatusAccepted {
			fail("%s import: the file was answered %d: %.300s", tc.name, got, data)
		}
		job = c.settled(job.ID)
		if job.State != "failed" || job.Error == nil || job.Error.Code != "client_blocked" || job.Error.Program != tc.load ||
			job.Error.Fix != "" || !strings.HasPrefix(job.Error.Message, blockedWords(tc.load)) {
			fail("%s import: the job ended %s with %+v, want failed with client_blocked naming %s and no fix", tc.name, job.State, job.Error, tc.load)
		}
		if len(job.Log) != 0 {
			fail("%s import: a client program wrote %q", tc.name, job.Log)
		}

		// Nothing ran, nothing is left.
		var list struct{ Jobs []jobView }
		c.must("GET", "/api/v1/transfers", nil, http.StatusOK, &list)
		for _, j := range list.Jobs {
			if j.State == "running" || j.State == "inspecting" || j.ID != job.ID {
				fail("%s: a job is left: %s %s", tc.name, j.ID, j.State)
			}
		}
		if after := folder(dataDir); !slices.Equal(after, before) {
			fail("%s: the data folder held %q before and holds %q after", tc.name, before, after)
		}
		if n := memoryFiles(pid); n != 0 {
			fail("%s: the service holds %d files in memory", tc.name, n)
		}
		if markerMade(env, tc.driver) {
			fail("%s import: the file's table %s was made: a client ran", tc.name, markerTable)
		}
		c.must("DELETE", "/api/v1/transfers/"+job.ID, nil, http.StatusNoContent, nil)
		c.must("DELETE", "/api/v1/connections/"+saved.ID, nil, http.StatusNoContent, nil)
		say("%s: export refused %d %s (%s), import failed %s (%s) after its inspection; no client ran, "+
			"no job working, nothing left in the data folder or in memory", tc.name, got, refusal, tc.dump, job.Error.Code, tc.load)
	}
	dropImportAccounts(env)
	say("the import accounts are removed")
}

// blockedRefusal requires the route's refusal of a client program the system
// did not let the program start: 422, exactly the members code, message,
// state, position and program, the code client_blocked, the program named, no
// fix. It returns the code.
func blockedRefusal(what string, status int, data []byte, program string) string {
	if status != http.StatusUnprocessableEntity {
		fail("%s: status %d, want 422: %.300s", what, status, data)
	}
	var body struct{ Error map[string]any }
	if err := json.Unmarshal(data, &body); err != nil {
		fail("%s: %v", what, err)
	}
	var keys []string
	for k := range body.Error {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"code", "message", "position", "program", "state"}) {
		fail("%s: the refusal's members are %q: %.300s", what, keys, data)
	}
	message, _ := body.Error["message"].(string)
	if body.Error["code"] != "client_blocked" || body.Error["program"] != program || !strings.HasPrefix(message, blockedWords(program)) {
		fail("%s: the refusal %.300s, want client_blocked naming %s", what, data, program)
	}
	return "client_blocked"
}

// settled reads a job until it no longer waits for its inspection.
func (c *client) settled(id string) jobView {
	deadline := time.Now().Add(time.Minute)
	for {
		var j jobView
		c.must("GET", "/api/v1/transfers/"+id, nil, http.StatusOK, &j)
		if j.State != "inspecting" {
			return j
		}
		if time.Now().After(deadline) {
			fail("the job %s is still inspecting after a minute", id)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// folder lists the names in the service's data folder.
func folder(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		fail("the data folder: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// memoryFiles counts the service's open files that are files in memory (the
// runner hands a command's files so on Linux).
func memoryFiles(pid int) int {
	dir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(dir)
	if err != nil {
		fail("the service's open files: %v", err)
	}
	n := 0
	for _, e := range entries {
		if link, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil && strings.HasPrefix(link, "/memfd:") {
			n++
		}
	}
	return n
}

// admin runs statements as an engine's administrator on the lab machine,
// outside the service (this check runs as root): PostgreSQL's client as the
// postgres account, in database db, MariaDB's as root over its socket. No
// statement carries a password: an account's password is given in the form
// the engine stores it in.
func admin(env map[string]string, driver, db, statements string) string {
	var cmd *exec.Cmd
	if driver == "postgresql" {
		cmd = exec.Command("runuser", "-u", "postgres", "--", "psql", "-p", env["PG_PORT"], "-d", db, "-X", "-q", "-A", "-t",
			"-v", "ON_ERROR_STOP=1", "-f", "-")
	} else {
		cmd = exec.Command("mariadb", "-S", env["MARIADB_SOCKET"], "-u", "root", "--batch", "--skip-column-names")
	}
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(statements)
	out, err := cmd.CombinedOutput()
	if err != nil {
		fail("as the %s administrator: %v: %.300s", driver, err, out)
	}
	return strings.TrimSpace(string(out))
}

// makeImportAccounts makes, on each engine, the import account and its
// database: on PostgreSQL a role with LOGIN alone that owns the database, on
// MariaDB a user with every right on that database alone.
func makeImportAccounts(env map[string]string, password string) {
	dropImportAccounts(env)
	admin(env, "postgresql", "postgres", "CREATE ROLE "+importAccount+" LOGIN PASSWORD '"+scramVerifier(password)+"';\n"+
		"CREATE DATABASE "+importAccount+" OWNER "+importAccount+";\n")
	admin(env, "mariadb", "", "CREATE USER '"+importAccount+"'@'%' IDENTIFIED VIA mysql_native_password USING '"+nativeHash(password)+"';\n"+
		"CREATE DATABASE "+importAccount+" CHARACTER SET utf8mb4;\n"+
		"GRANT ALL PRIVILEGES ON `"+strings.ReplaceAll(importAccount, "_", `\_`)+"`.* TO '"+importAccount+"'@'%';\n")
	say("an import account and its database made on each engine")
}

func dropImportAccounts(env map[string]string) {
	admin(env, "postgresql", "postgres", "DROP DATABASE IF EXISTS "+importAccount+" WITH (FORCE);\nDROP ROLE IF EXISTS "+importAccount+";\n")
	admin(env, "mariadb", "", "DROP DATABASE IF EXISTS "+importAccount+";\nDROP USER IF EXISTS '"+importAccount+"'@'%';\n")
}

// markerMade reports whether the import's table exists in the import account's
// database.
func markerMade(env map[string]string, driver string) bool {
	if driver == "postgresql" {
		return admin(env, driver, importAccount, "SELECT count(*) FROM pg_class WHERE relname = '"+markerTable+"';\n") != "0"
	}
	return admin(env, driver, "", "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = '"+importAccount+
		"' AND table_name = '"+markerTable+"';\n") != "0"
}

// scramVerifier is the form PostgreSQL stores a password in, which CREATE ROLE
// takes as it is ("Password Authentication": SCRAM-SHA-256$<iterations>:<salt>
// $<StoredKey>:<ServerKey>, RFC 7677 and RFC 5802).
func scramVerifier(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	salted, err := pbkdf2.Key(sha256.New, password, salt, 4096, 32)
	if err != nil {
		fail("the password's stored form: %v", err)
	}
	mac := func(msg string) []byte {
		h := hmac.New(sha256.New, salted)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$4096:" + b64(salt) + "$" + b64(stored[:]) + ":" + b64(mac("Server Key"))
}

// nativeHash is the form MariaDB's mysql_native_password stores a password in:
// "*" and the SHA-1 of the SHA-1 of the password in upper-case hexadecimal
// ("Authentication Plugin - mysql_native_password").
func nativeHash(password string) string {
	first := sha1.Sum([]byte(password))
	second := sha1.Sum(first[:])
	return "*" + strings.ToUpper(hex.EncodeToString(second[:]))
}
