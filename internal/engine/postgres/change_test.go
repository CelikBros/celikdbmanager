package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// changeFixture is the conformance suite's fixture of the changes of rows.
// The lab's server writes a timestamp with time zone in its zone,
// Europe/Istanbul, three hours ahead of UTC all year (run on the lab).
func changeFixture(*testing.T) conformance.ChangeFixture {
	long := strings.Repeat("x", 10000)
	statement := engine.CodeStatement
	return conformance.ChangeFixture{
		Make: []string{
			"DROP TABLE IF EXISTS chg, chg_trig, chg_keys, chg_seen, chg_seen_log, chg_slow",
			"DROP FUNCTION IF EXISTS chg_refuse()",
			"DROP FUNCTION IF EXISTS chg_seen_log()",
			"DROP FUNCTION IF EXISTS chg_slow()",
			"DROP TYPE IF EXISTS chg_mood",
			"CREATE TYPE chg_mood AS ENUM ('calm', 'glad')",
			`CREATE TABLE chg (id int PRIMARY KEY, t text, d text DEFAULT 'dflt', g int GENERATED ALWAYS AS (id * 2) STORED,
				i2 smallint, i8 bigint, num numeric(10,3), fl double precision, b boolean, dt date, ts timestamp,
				tz timestamptz, tm time, iv interval, js jsonb, jt json, arr int[], tarr text[], mood chg_mood,
				by bytea, u uuid, ch char(5), vc varchar(5), ip inet)`,
			"CREATE TABLE chg_trig (id int PRIMARY KEY, x text)",
			`CREATE FUNCTION chg_refuse() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'refused by the trigger'; END$$`,
			"CREATE TRIGGER chg_refuse BEFORE INSERT ON chg_trig FOR EACH ROW EXECUTE FUNCTION chg_refuse()",
			`CREATE TABLE chg_keys (k1 text, k2 numeric(12,4), k3 timestamptz, k4 uuid, k5 chg_mood, v text,
				PRIMARY KEY (k1, k2, k3, k4, k5))`,
			"CREATE TABLE chg_seen (id int PRIMARY KEY, x text)",
			"CREATE TABLE chg_seen_log (n int GENERATED ALWAYS AS IDENTITY PRIMARY KEY, q text, l text)",
			// current_query: "Text of the currently executing query, as
			// submitted by the client" ("Session Information Functions").
			// The driver's sessions look up names in pg_catalog only, so
			// the log is named with the trigger's own schema.
			`CREATE FUNCTION chg_seen_log() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN
				EXECUTE format('INSERT INTO %I.chg_seen_log (q, l) VALUES ($1, $2)', TG_TABLE_SCHEMA)
					USING current_query(), current_setting('statement_timeout') || ' ' || current_setting('lock_timeout');
				RETURN NULL; END$$`,
			"CREATE TRIGGER chg_seen AFTER INSERT OR UPDATE OR DELETE ON chg_seen FOR EACH ROW EXECUTE FUNCTION chg_seen_log()",
			"CREATE TABLE chg_slow (id int PRIMARY KEY)",
			fmt.Sprintf(`CREATE FUNCTION chg_slow() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM pg_sleep(%d); RETURN NEW; END$$`,
				int(conformance.SlowFor.Seconds())),
			"CREATE TRIGGER chg_slow BEFORE INSERT ON chg_slow FOR EACH ROW EXECUTE FUNCTION chg_slow()",
		},
		Drop: []string{
			"DROP TABLE IF EXISTS chg, chg_trig, chg_keys, chg_seen, chg_seen_log, chg_slow",
			"DROP FUNCTION IF EXISTS chg_refuse()",
			"DROP FUNCTION IF EXISTS chg_seen_log()",
			"DROP FUNCTION IF EXISTS chg_slow()",
			"DROP TYPE IF EXISTS chg_mood",
		},
		Default: "dflt",
		// The request's limit of 30 seconds, and the lock limit of a
		// structure read (engine.StructureLockWait), as SHOW writes them.
		Seen:          "30s 2s",
		SeenStatement: true,
		Values: []conformance.ChangeValue{
			{Column: "t", Input: "ığüşöç 😀 'q'", Want: "ığüşöç 😀 'q'"},
			{Column: "t", Input: long, Want: long[:conformance.Limits.MaxCellBytes]},
			{Column: "i2", Input: "32767", Want: "32767"},
			{Column: "i2", Input: "-32768", Want: "-32768"},
			{Column: "i2", Input: "32768", Code: statement},
			{Column: "i2", Input: "1.5", Code: statement},
			{Column: "i2", Input: "abc", Code: statement},
			{Column: "i8", Input: conformance.Big, Want: conformance.Big},
			{Column: "num", Input: "1234567.125", Want: "1234567.125"},
			// The input of numeric rounds to the column's scale
			// ("Arbitrary Precision Numbers": "the value will be rounded
			// to the specified number of fractional digits").
			{Column: "num", Input: "1.2345", Want: "1.235"},
			{Column: "num", Input: "12345678.1", Code: statement},
			{Column: "fl", Input: "0.1", Want: "0.1"},
			{Column: "fl", Input: "1e308", Want: "1e+308"},
			{Column: "fl", Input: "NaN", Want: "NaN"},
			{Column: "b", Input: "true", Want: "t"},
			{Column: "b", Input: "no", Want: "f"},
			{Column: "b", Input: "maybe", Code: statement},
			{Column: "dt", Input: "2024-02-29", Want: "2024-02-29"},
			{Column: "dt", Input: "2023-02-29", Code: statement},
			{Column: "ts", Input: "2024-02-29 13:14:15.123456", Want: "2024-02-29 13:14:15.123456"},
			{Column: "tz", Input: "2024-02-29 15:14:15.5+02", Want: "2024-02-29 16:14:15.5+03"},
			{Column: "tm", Input: "13:14:15", Want: "13:14:15"},
			{Column: "iv", Input: "1 day 2 hours", Want: "1 day 02:00:00"},
			{Column: "js", Input: `{"b": 1, "a": [1, 2]}`, Want: `{"a": [1, 2], "b": 1}`},
			{Column: "js", Input: "not json", Code: statement},
			{Column: "jt", Input: `{"b":1,  "a":2}`, Want: `{"b":1,  "a":2}`},
			{Column: "arr", Input: "{1,2,3}", Want: "{1,2,3}"},
			{Column: "tarr", Input: `{"a b",NULL,"c\"d",""}`, Want: `{"a b",NULL,"c\"d",""}`},
			{Column: "mood", Input: "glad", Want: "glad"},
			{Column: "mood", Input: "sad", Code: statement},
			{Column: "by", Input: "00ff10"},
			{Column: "by", Input: ""},
			{Column: "u", Input: "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11", Want: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"},
			{Column: "ch", Input: "ab", Want: "ab   "},
			{Column: "vc", Input: "abcde", Want: "abcde"},
			{Column: "vc", Input: "abcdef", Code: statement},
			{Column: "ip", Input: "192.168.0.1/24", Want: "192.168.0.1/24"},
		},
		Keys: []conformance.ChangeValue{
			{Column: "k1", Input: `a'b "c" \ ş`, Want: `a'b "c" \ ş`},
			{Column: "k2", Input: "12.5", Want: "12.5000"},
			{Column: "k3", Input: "2024-02-29 15:14:15.5+02", Want: "2024-02-29 16:14:15.5+03"},
			{Column: "k4", Input: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", Want: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"},
			{Column: "k5", Input: "calm", Want: "calm"},
		},
	}
}

// TestWhichRelationsAreChanged describes, on the shared lab, a relation of
// each kind the driver decides on, and holds each to its editability and
// reason; then changes a partitioned table, whose rows live in its
// partitions, and moves a row between two of them.
func TestWhichRelationsAreChanged(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	s, err := New().Open(ctx, network(env, env["USER"], tlsEncrypt), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	// Closed after the database is dropped (t.Cleanup runs last first).
	t.Cleanup(func() { _ = s.Close() })
	const db = "cdmtest_edit"
	exec := func(scope engine.Path, statements ...string) {
		t.Helper()
		c, err := s.Console(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conformance.Exec(t, c, statements...)
	}
	exec(nil, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)", "CREATE DATABASE "+db)
	t.Cleanup(func() { exec(nil, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)") })
	scope := engine.Path{db, "public"}
	exec(scope,
		"CREATE TABLE plain (id int PRIMARY KEY, a int GENERATED ALWAYS AS IDENTITY, b int GENERATED BY DEFAULT AS IDENTITY, "+
			"g int GENERATED ALWAYS AS (id + 1) STORED, t text)",
		"CREATE VIEW v AS SELECT id FROM plain",
		"CREATE MATERIALIZED VIEW mv AS SELECT id FROM plain",
		"CREATE TABLE ruled (id int PRIMARY KEY)",
		"CREATE RULE r AS ON INSERT TO ruled DO INSTEAD NOTHING",
		"CREATE TABLE parent (id int PRIMARY KEY)",
		"CREATE TABLE child (id int PRIMARY KEY) INHERITS (parent)",
		"CREATE TABLE part (id int, k int, t text, PRIMARY KEY (id, k)) PARTITION BY RANGE (k)",
		"CREATE TABLE part1 PARTITION OF part FOR VALUES FROM (0) TO (10)",
		"CREATE TABLE part2 PARTITION OF part FOR VALUES FROM (10) TO (20)",
		"CREATE TABLE nokey (a int)",
		"CREATE TABLE bykey (k bytea PRIMARY KEY)",
		"CREATE TYPE pair AS (a int, b int)",
		"CREATE TABLE compkey (k pair PRIMARY KEY)",
		"CREATE TABLE triggered (id int PRIMARY KEY)",
		"CREATE FUNCTION nothing() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
		"CREATE TRIGGER tr BEFORE INSERT ON triggered FOR EACH ROW EXECUTE FUNCTION nothing()",
		"CREATE TABLE referenced (id int PRIMARY KEY)",
		"CREATE TABLE referencing (id int PRIMARY KEY, r int REFERENCES referenced ON DELETE CASCADE)",
	)
	// A temporary table belongs to the console's session, not to the
	// pool's.
	holder, err := s.Console(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	conformance.Exec(t, holder, "CREATE TEMPORARY TABLE tmp (id int PRIMARY KEY)")
	tempSchema := must(t, holder, "SELECT nspname::text FROM pg_namespace WHERE oid = pg_my_temp_schema()")[0]

	at := func(schema, name string, kind engine.Kind) engine.Ref {
		return engine.Ref{Path: engine.Path{db, schema}, Kind: kind, Name: name}
	}
	table, view := engine.KindTable, engine.KindView
	for _, c := range []struct {
		ref    engine.Ref
		reason engine.Text
		notes  []engine.Text
	}{
		{ref: at("public", "plain", table)},
		{ref: at("public", "v", view), reason: editView},
		{ref: at("public", "mv", KindMaterializedView), reason: editMaterialized},
		{ref: at("public", "ruled", table), reason: editRules},
		{ref: at("public", "parent", table), reason: editInherited},
		{ref: at("public", "child", table)},
		{ref: at("public", "part", table)},
		{ref: at("public", "part1", table)},
		{ref: at("public", "nokey", table), reason: editNoKey},
		{ref: at("public", "bykey", table), reason: editKeyType},
		{ref: at("public", "compkey", table), reason: editKeyType},
		{ref: at("public", "triggered", table), notes: []engine.Text{noteTriggers}},
		{ref: at("public", "referenced", table), notes: []engine.Text{noteCascade}},
		{ref: at("pg_catalog", "pg_class", table), reason: editSystem},
		{ref: at(tempSchema, "tmp", table), reason: editTemporary},
	} {
		rel, err := s.Describe(ctx, c.ref)
		if err != nil {
			t.Errorf("%s: %v", c.ref.Name, err)
			continue
		}
		e := rel.Edit
		if e.Reason != c.reason || (c.reason == "") != (e.Insert && e.Update && e.Delete) ||
			fmt.Sprint(e.Notes) != fmt.Sprint(c.notes) {
			t.Errorf("%s: %+v, want the reason %q and the notes %v", c.ref.Name, e, c.reason, c.notes)
		}
		if err := engine.CheckEditing(New(), e); err != nil {
			t.Errorf("%s: %v", c.ref.Name, err)
		}
		if c.reason != "" {
			_, err := s.Plan(ctx, engine.ChangeRequest{Relation: c.ref, Kind: engine.ChangeInsert, Limits: conformance.Limits})
			if engine.CodeOf(err) != engine.CodeNotSupported {
				t.Errorf("%s: an insert planned: %v", c.ref.Name, err)
			}
		}
	}

	rel, err := s.Describe(ctx, at("public", "plain", table))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]engine.Settable{
		"id": {Insert: true, Update: true, Text: true}, "a": {Text: true}, "b": {Insert: true, Update: true, Text: true},
		"g": {}, "t": {Insert: true, Update: true, Text: true},
	}
	for _, c := range rel.Columns {
		if c.Settable != want[c.Name] {
			t.Errorf("plain.%s: %+v, want %+v", c.Name, c.Settable, want[c.Name])
		}
	}

	t.Run("a partitioned table is changed as one table", func(t *testing.T) {
		part := at("public", "part", table)
		run := func(req engine.ChangeRequest) engine.ChangeResult {
			t.Helper()
			req.Relation, req.Limits = part, conformance.Limits
			change, err := s.Plan(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			r, err := change.Run(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		run(engine.ChangeRequest{Kind: engine.ChangeInsert, Set: []engine.Input{{Column: "id", Text: "1"}, {Column: "k", Text: "5"}}})
		key := func(k string) engine.RowRef {
			return engine.RowRef{Values: map[string]engine.Value{"id": {Text: "1", Size: 1}, "k": {Text: k, Size: int64(len(k))}}}
		}
		r := run(engine.ChangeRequest{Kind: engine.ChangeUpdate, Rows: []engine.RowRef{key("5")}, Set: []engine.Input{{Column: "k", Text: "15"}}})
		if r.Row == nil || r.Row[1].Text != "15" {
			t.Errorf("the row moved: %+v", r)
		}
		c, err := s.Console(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if got := must(t, c, "SELECT count(*)::text FROM part2"); got[0] != "1" {
			t.Errorf("the second partition holds %v rows", got)
		}
		if r := run(engine.ChangeRequest{Kind: engine.ChangeDelete, Rows: []engine.RowRef{key("15")}}); r.Deleted != 1 {
			t.Errorf("the delete: %+v", r)
		}
	})
}
