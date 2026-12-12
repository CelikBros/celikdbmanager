package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// tableCautionPort is the port of the private cluster of the structure
// change's caution.
const tableCautionPort = 55533

// TestTheCautionForASuperusersStructureChange proves the caution of a
// structure change on a private cluster, with writeFixture's accounts and
// recorder. What a change of s.idx reaches: a change of a column's type
// rewrites the table and rebuilds its indexes ("ALTER TABLE": "changing the
// type of an existing column will require the entire table and its indexes
// to be rewritten"), and rebuilding the index on a.fimm(x) evaluates ownera's
// function for every row ("CREATE INDEX": an index expression is computed
// for each row when the index is built). The superuser's plan without the
// token, or with another, is refused with the caution and runs nothing; with
// it, the plan carries the caution, and its run runs ownera's code with a
// superuser's rights (the recorder: the control). A caution that arises
// between the plan and the run refuses the run, with nothing changed. ownera,
// not a superuser, changing its own table of the same kind, gets none.
func TestTheCautionForASuperusersStructureChange(t *testing.T) {
	cl := startCluster(t, "cdmtest_tcaution_", tableCautionPort, "UTF8")
	su := cl.open(t)
	secret := make([]byte, 16)
	_, _ = rand.Read(secret)
	plainPassword := hex.EncodeToString(secret)
	ctx := context.Background()
	admin, err := su.Console(ctx, engine.Path{"postgres"})
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	conformance.Exec(t, admin, writeFixture(plainPassword)...)
	conformance.Exec(t, admin,
		"INSERT INTO s.idx VALUES (1, 1), (2, 2)",
		// ownera's own table, with an index on its own function.
		"CREATE TABLE a.own (id int PRIMARY KEY, x int)",
		"CREATE INDEX ON a.own (a.fimm(x))",
		"ALTER TABLE a.own OWNER TO ownera",
		"INSERT INTO a.own VALUES (1, 1)",
	)
	ranAs(t, admin)
	tables := su.(engine.Tables)
	at := func(schema, name string) engine.Ref {
		return engine.Ref{Path: engine.Path{"postgres", schema}, Kind: engine.KindTable, Name: name}
	}
	widen := func(s engine.Tables, ref engine.Ref) engine.TableRequest {
		t.Helper()
		def, err := s.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		was, _ := def.Find("id")
		now := was
		now.Type = engine.ColumnType{Name: "bigint"}
		return engine.TableRequest{Table: ref, Ops: []engine.TableOp{{Kind: engine.OpChangeColumn, WasColumn: &was, Column: &now}}}
	}
	idType := func(ref engine.Ref) string {
		t.Helper()
		def, err := tables.TableDef(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := def.Find("id")
		return c.Type.Name
	}

	t.Run("the caution is accepted before the plan is made, and the run is the control", func(t *testing.T) {
		req := widen(tables, at("s", "idx"))
		_, err := tables.PlanTable(ctx, req)
		var e *engine.Error
		if !errors.As(err, &e) || e.Code != engine.CodeCaution || e.Caution == nil {
			t.Fatalf("a plan without the token: %v", err)
		}
		if fmt.Sprint(e.Caution.Owners) != "[ownera]" || e.Caution.Reason != reasonWriteOwners {
			t.Errorf("the caution %+v", e.Caution)
		}
		wrong := req
		wrong.Acknowledged = e.Caution.Token + "0"
		if _, err := tables.PlanTable(ctx, wrong); engine.CodeOf(err) != engine.CodeCaution {
			t.Errorf("a plan with another token: %v", err)
		}
		if super, plain := ranAs(t, admin); super || plain {
			t.Errorf("the refused plans ran the account's code (as a superuser %v, as the account %v)", super, plain)
		}
		req.Acknowledged = e.Caution.Token
		change, err := tables.PlanTable(ctx, req)
		if err != nil {
			t.Fatalf("a plan with the token: %v", err)
		}
		if p := change.Plan(); p.Caution == nil || p.Caution.Token != e.Caution.Token {
			t.Errorf("the plan carries the caution %+v", p.Caution)
		}
		if err := engine.CheckTablePlan(New(), req, change.Plan()); err != nil {
			t.Error(err)
		}
		if _, err := change.Run(ctx); err != nil {
			t.Fatalf("the run: %v", err)
		}
		if super, _ := ranAs(t, admin); !super {
			t.Errorf("the control did not fire: the rewrite ran none of the account's code with a superuser's rights")
		}
		if got := idType(at("s", "idx")); got != "bigint" {
			t.Errorf("the column reads back as %s", got)
		}
	})

	t.Run("a caution that arises between the plan and the run refuses the run", func(t *testing.T) {
		req := widen(tables, at("s", "plain"))
		change, err := tables.PlanTable(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if change.Plan().Caution != nil {
			t.Fatalf("a table wholly the superuser's has a caution %+v", change.Plan().Caution)
		}
		conformance.Exec(t, admin, "CREATE TRIGGER late BEFORE INSERT ON s.plain FOR EACH ROW EXECUTE FUNCTION a.trg()")
		defer conformance.Exec(t, admin, "DROP TRIGGER late ON s.plain")
		ranAs(t, admin)
		if _, err := change.Run(ctx); engine.CodeOf(err) != engine.CodeCaution {
			t.Errorf("the run: %v, want %s", err, engine.CodeCaution)
		}
		if super, plain := ranAs(t, admin); super || plain {
			t.Errorf("the refused run ran the account's code (as a superuser %v, as the account %v)", super, plain)
		}
		if got := idType(at("s", "plain")); got != "integer" {
			t.Errorf("the refused run changed the column to %s", got)
		}
	})

	// A plan made under a caution whose cause is gone at run is made again:
	// the run answers structure_changed (the plan no longer fits what the
	// server says now), not a caution with nothing in it; a caution of other
	// accounts at run is answered with that caution. Neither run changes the
	// column.
	t.Run("a caution that is gone or another at run refuses the run", func(t *testing.T) {
		planned := func() (engine.TableChange, string) {
			t.Helper()
			conformance.Exec(t, admin, "CREATE TRIGGER brief BEFORE INSERT ON s.plain FOR EACH ROW EXECUTE FUNCTION a.trg()")
			req := widen(tables, at("s", "plain"))
			_, err := tables.PlanTable(ctx, req)
			var e *engine.Error
			if !errors.As(err, &e) || e.Code != engine.CodeCaution || e.Caution == nil {
				t.Fatalf("a plan without the token: %v", err)
			}
			req.Acknowledged = e.Caution.Token
			change, err := tables.PlanTable(ctx, req)
			if err != nil {
				t.Fatalf("a plan with the token: %v", err)
			}
			return change, e.Caution.Token
		}
		change, _ := planned()
		conformance.Exec(t, admin, "DROP TRIGGER brief ON s.plain")
		_, err := change.Run(ctx)
		var e *engine.Error
		if !errors.As(err, &e) || e.Code != engine.CodeStructureChanged || e.Caution != nil || e.Message == "" {
			t.Errorf("the run after the caution's cause is gone: %#v, want %s with words", err, engine.CodeStructureChanged)
		}
		if got := idType(at("s", "plain")); got != "integer" {
			t.Errorf("the refused run changed the column to %s", got)
		}

		conformance.Exec(t, admin,
			"CREATE ROLE ownerb NOLOGIN",
			`CREATE FUNCTION s.btrg() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$`,
			"ALTER FUNCTION s.btrg() OWNER TO ownerb")
		change, token := planned()
		conformance.Exec(t, admin, "DROP TRIGGER brief ON s.plain",
			"CREATE TRIGGER brief BEFORE INSERT ON s.plain FOR EACH ROW EXECUTE FUNCTION s.btrg()")
		defer conformance.Exec(t, admin, "DROP TRIGGER brief ON s.plain")
		_, err = change.Run(ctx)
		if !errors.As(err, &e) || e.Code != engine.CodeCaution || e.Caution == nil || e.Caution.Token == token ||
			fmt.Sprint(e.Caution.Owners) != "[ownerb]" {
			t.Errorf("the run under another account's caution: %#v", err)
		}
		if got := idType(at("s", "plain")); got != "integer" {
			t.Errorf("the refused run changed the column to %s", got)
		}
	})

	t.Run("an account that is not a superuser gets none", func(t *testing.T) {
		as := cl.openAs(t, "ownera", plainPassword).(engine.Tables)
		req := widen(as, at("a", "own"))
		change, err := as.PlanTable(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if change.Plan().Caution != nil {
			t.Errorf("a caution %+v", change.Plan().Caution)
		}
		if _, err := change.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if super, plain := ranAs(t, admin); super || !plain {
			t.Errorf("the account's change ran its code as a superuser %v, as the account %v", super, plain)
		}
	})
}
