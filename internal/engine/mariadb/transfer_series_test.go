package mariadb

import (
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The guard the import rests on, --sandbox, came to each release series in
// its own minor version of May 2024 ("MariaDB Dump File Compatibility
// Change", 17 May 2024: "MariaDB 10.5.25, 10.6.18, 10.11.8, 11.0.6, 11.1.5,
// 11.2.4 and 11.4.2"): a client of one of those series is new enough from that
// version on, one of a later series from its first, and one of a series the
// guard never came to (10.4 and older, 10.7 to 10.10, 11.3) never.
func TestTheClientIsNewEnoughByItsReleaseSeries(t *testing.T) {
	for _, program := range []string{programLoad, programDump} {
		check := versionCheck(program, true)
		for version, want := range map[string]bool{
			"10.4.34": false, "10.5.24": false, "10.5.25": true, "10.6.17": false, "10.6.18": true, "10.6.22": true,
			"10.7.8": false, "10.10.7": false, "10.11.7": false, "10.11.8": true, "10.11.14": true,
			"11.0.5": false, "11.0.6": true, "11.1.4": false, "11.1.5": true, "11.2.3": false, "11.2.4": true,
			"11.3.2": false, "11.4.1": false, "11.4.2": true, "11.8.9": true, "12.1.2": true,
		} {
			line := program + "  Ver 15.1 Distrib " + version + "-MariaDB, for debian-linux-gnu (x86_64)"
			if program == programDump {
				line = program + " from " + version + "-MariaDB, client 10.20 for debian-linux-gnu (x86_64)"
			}
			if found, ok := transfer.Version(line, check); ok != want || found != version {
				t.Errorf("%s %s: read %q, new enough %v, want %v", program, version, found, ok, want)
			}
		}
	}
}

// A client of an older series answers the server's switch to
// mysql_old_password with a hash of the password, and no option of its
// command closes that (seen on the second lab machine with the programs of
// 10.11.14 against a stand-in server, over TCP without TLS and with TLS
// unverified; the programs of 11.8.9 do not answer:
// TestTheClientProgramHandsThePasswordOverOnlyWhereTheSessionDoes). So an
// older series is taken only over the local socket. Under TLS verified over
// TCP the client must be held to the certificate the session verified, by a
// fingerprint, which the programs of the older series cannot be given
// (clientCheck): only 11.4.2 and newer are taken there, as over TCP without
// verified TLS, each with words that say why.
func TestAnOlderSeriesIsTakenOnlyOverTheSocket(t *testing.T) {
	for _, c := range []struct {
		name     string
		values   map[string]string
		protects bool
		fix      engine.Text
	}{
		{"socket", map[string]string{fieldVia: viaSocket, fieldSocket: "/run/mysqld/mysqld.sock"}, true, "mariadb.transfer.fix_client"},
		{"verify", map[string]string{fieldVia: viaNetwork, fieldHost: "127.0.0.1", fieldPort: "3306", fieldTLS: tlsVerify}, false, "mariadb.transfer.fix_client_verified"},
		{"encrypt", map[string]string{fieldVia: viaNetwork, fieldHost: "127.0.0.1", fieldPort: "3306", fieldTLS: tlsEncrypt}, false, "mariadb.transfer.fix_client_network"},
		{"off", map[string]string{fieldVia: viaNetwork, fieldHost: "127.0.0.1", fieldPort: "3306", fieldTLS: tlsOff}, false, "mariadb.transfer.fix_client_network"},
	} {
		c.values[fieldUser] = "u"
		st, err := readTarget(engine.Target{Driver: ID, Values: c.values}, password("p"))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		s := &session{settings: st, mariadb: true}
		for _, program := range []string{programDump, programLoad} {
			cmd := engine.Command{Program: program, Version: s.clientCheck(program)}
			line := cmd.Program + "  Ver 15.1 Distrib 10.11.14-MariaDB, for debian-linux-gnu (x86_64)"
			if _, ok := transfer.Version(line, cmd.Version); ok != c.protects {
				t.Errorf("%s: %s 10.11.14 taken %v, want %v", c.name, cmd.Program, ok, c.protects)
			}
			line = cmd.Program + " from 11.4.2-MariaDB, client 15.2 for debian-linux-gnu (x86_64)"
			if _, ok := transfer.Version(line, cmd.Version); !ok {
				t.Errorf("%s: %s 11.4.2 refused", c.name, cmd.Program)
			}
			if cmd.Version.Fix != c.fix {
				t.Errorf("%s: %s fix %q, want %q", c.name, cmd.Program, cmd.Version.Fix, c.fix)
			}
		}
	}
}
