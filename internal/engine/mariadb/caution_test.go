package mariadb

import (
	"context"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// cautionsOf makes the conformance suite's relations for the caution: the
// plain user's view of the invoker's security, which the lab user may read,
// gives a caution that names the plain user; a change of its definer makes
// the token stale. The plain user's view of the definer's security, the lab
// user's own view of the invoker's security and a table give none.
func cautionsOf(env map[string]string) func(t *testing.T, s engine.Session) []conformance.CautionCase {
	return func(t *testing.T, s engine.Session) []conformance.CautionCase {
		t.Helper()
		const db = "cdmtest_caution"
		ctx := context.Background()
		plainUser := "'" + env["PLAIN_USER"] + "'@'%'"
		execIn(t, s, nil, "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db+" CHARACTER SET utf8mb4")
		asRoot(t, env, "GRANT ALL ON "+db+".* TO "+plainUser)
		t.Cleanup(func() {
			asRoot(t, env, "REVOKE ALL ON "+db+".* FROM "+plainUser)
			execIn(t, s, nil, "DROP DATABASE IF EXISTS "+db)
		})
		scope := engine.Path{db}
		plain, err := New().Open(ctx, network(env, env["PLAIN_USER"], tlsEncrypt), password(env["PLAIN_PASSWORD"]))
		if err != nil {
			t.Fatalf("the plain user cannot sign in: %v", err)
		}
		defer plain.Close()
		execIn(t, plain, scope,
			"CREATE TABLE t (id int PRIMARY KEY, x int)",
			"INSERT INTO t VALUES (1, 1), (2, 2)",
			"CREATE SQL SECURITY INVOKER VIEW v_inv AS SELECT id, x FROM t",
			"CREATE SQL SECURITY DEFINER VIEW v_def AS SELECT id, x FROM t")
		execIn(t, s, scope, "CREATE SQL SECURITY INVOKER VIEW v_mine AS SELECT id, x FROM t")
		at := func(name string, kind engine.Kind) engine.Ref {
			return engine.Ref{Path: scope, Kind: kind, Name: name}
		}
		return []conformance.CautionCase{
			{Name: "another account's view of the invoker's security", Ref: at("v_inv", engine.KindView),
				Owners: []string{env["PLAIN_USER"] + "@%"}, Reason: reasonInvokerView,
				Change: func(t *testing.T) {
					asRoot(t, env, "ALTER DEFINER = 'root'@'localhost' SQL SECURITY INVOKER VIEW "+db+".v_inv AS SELECT id, x FROM "+db+".t")
				}},
			{Name: "another account's view of the definer's security", Ref: at("v_def", engine.KindView)},
			{Name: "the reader's own view of the invoker's security", Ref: at("v_mine", engine.KindView)},
			{Name: "another account's table", Ref: at("t", engine.KindTable)},
		}
	}
}
