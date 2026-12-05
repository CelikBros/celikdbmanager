package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/engine/conformance"
)

// A partition is left out of its schema's listing of tables and of the count
// of the schema's tables, and still opens by its name: Describe and Read
// answer for it as for any table (relkinds, Session.Describe).
func TestAPartitionIsLeftOutAndStillOpens(t *testing.T) {
	const db = "cdmtest_partition"
	s, c := throwaway(t, db)
	conformance.Exec(t, c,
		"CREATE TABLE parted (k int, v text) PARTITION BY RANGE (k)",
		"CREATE TABLE parted_low PARTITION OF parted FOR VALUES FROM (0) TO (100)",
		"CREATE TABLE parted_high PARTITION OF parted FOR VALUES FROM (100) TO (200)",
		"CREATE TABLE plain (k int)",
		"INSERT INTO parted VALUES (1, 'one'), (150, 'high')")
	ctx := context.Background()
	scope := engine.Path{db, "public"}
	listing, err := s.List(ctx, scope, "", engine.KindTable)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range listing.Objects {
		names = append(names, o.Ref.Name)
	}
	if strings.Join(names, ",") != "parted,plain" {
		t.Fatalf("the schema lists the tables %q, want parted and plain without the partitions", names)
	}
	kinds, err := s.Kinds(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kinds {
		if k.Kind == engine.KindTable && k.Count != 2 {
			t.Fatalf("the schema counts %d tables, want 2 without the partitions", k.Count)
		}
	}
	low := engine.Ref{Path: scope, Kind: engine.KindTable, Name: "parted_low"}
	rel, err := s.Describe(ctx, low)
	if err != nil || len(rel.Columns) != 2 {
		t.Fatalf("describing the partition: %+v %v", rel, err)
	}
	rows, err := s.Read(ctx, engine.ReadRequest{Relation: low, Limits: conformance.Limits})
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next(ctx) {
		n++
		if got := rows.Row()[1].Text; got != "one" {
			t.Fatalf("the partition's row: %q", got)
		}
	}
	if err := rows.Err(); err != nil || n != 1 {
		t.Fatalf("reading the partition: %d rows, %v", n, err)
	}
}

// A Read and a Count of a table that another session holds ACCESS EXCLUSIVE on
// are answered with engine.CodeLocked within the lock limit (readGuard). The
// table has no default, index or key, so its description takes no lock of
// its own (pg_get_expr is not called): it is the read's SELECT that waits,
// which waited until the read's own time limit before.
func TestAReadOfABareTableUnderALockIsLocked(t *testing.T) {
	const db = "cdmtest_read_locked"
	s, c := throwaway(t, db)
	conformance.Exec(t, c, "CREATE TABLE bare (k int)", "INSERT INTO bare VALUES (1)")
	holder, err := s.Console(context.Background(), engine.Path{db})
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	conformance.Exec(t, holder, "BEGIN", "LOCK TABLE bare IN ACCESS EXCLUSIVE MODE")
	ctx := context.Background()
	ref := engine.Ref{Path: engine.Path{db, "public"}, Kind: engine.KindTable, Name: "bare"}
	limits := engine.Limits{Timeout: 30 * time.Second, MaxRows: 10, MaxCellBytes: 100}
	if _, err := s.Describe(ctx, ref); err != nil {
		t.Fatalf("the description waited for the lock: %v", err)
	}
	timed := func(what string, fn func() error) {
		t.Helper()
		start := time.Now()
		err := fn()
		took := time.Since(start)
		if engine.CodeOf(err) != engine.CodeLocked || took > engine.StructureLockWait+3*time.Second {
			t.Errorf("%s under the lock: %v after %v, want %q within the lock limit", what, err, took, engine.CodeLocked)
		}
	}
	timed("a read", func() error {
		rows, err := s.Read(ctx, engine.ReadRequest{Relation: ref, Limits: limits})
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next(ctx) {
		}
		return rows.Err()
	})
	timed("a count", func() error {
		_, err := s.Count(ctx, engine.CountRequest{Relation: ref, Limits: limits})
		return err
	})
}

// The longest name a routine can have (procName): 63 bytes, and 100 arguments,
// each an array of a type whose name and schema's name are 63 quotes, which
// format_type writes quoted and doubled: 26,163 bytes. It is listed and found
// by that name, and a page of routines is bounded by the bytes of its names
// (procPage), the next page holding the rest.
func TestTheLongestRoutineNames(t *testing.T) {
	const db = "cdmtest_long_routines"
	s, c := throwaway(t, db)
	quotes := strings.Repeat(`""`, 63)
	typ := `"` + quotes + `"."` + quotes + `"`
	args := strings.TrimSuffix(strings.Repeat(typ+"[], ", 100), ", ")
	statements := []string{
		`CREATE SCHEMA "` + quotes + `"`,
		`CREATE TYPE ` + typ + ` AS (a int)`,
		"CREATE SCHEMA r",
	}
	for _, letter := range []string{"a", "b", "c"} {
		statements = append(statements, "CREATE FUNCTION r."+strings.Repeat(letter, 63)+"("+args+") RETURNS int LANGUAGE sql AS 'SELECT 1'")
	}
	conformance.Exec(t, c, statements...)
	scope := engine.Path{db, "r"}
	ctx := context.Background()
	listing, err := s.List(ctx, scope, "", engine.KindFunction)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Objects) != 3 || listing.More {
		t.Fatalf("the routines: %d, more %v", len(listing.Objects), listing.More)
	}
	name := listing.Objects[0].Ref.Name
	const want = 63 + 1 + 100*259 + 99*2 + 1
	if len(name) != want || !strings.HasPrefix(name, strings.Repeat("a", 63)+`("`) {
		t.Fatalf("the longest name is %d bytes, want %d: %.80s", len(name), want, name)
	}
	if _, err := s.Facts(ctx, listing.Objects[0].Ref); err != nil {
		t.Fatalf("the routine is not found by its name: %v", err)
	}

	old := procPage
	procPage = want + 1000
	defer func() { procPage = old }()
	first, err := s.List(ctx, scope, "", engine.KindFunction)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Objects) != 2 || !first.More {
		t.Fatalf("a page bounded by %d bytes holds %d routines, more %v; want 2 and more", procPage, len(first.Objects), first.More)
	}
	rest, err := s.List(ctx, scope, first.Objects[1].Ref.Name, engine.KindFunction)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Objects) != 1 || rest.More || !strings.HasPrefix(rest.Objects[0].Ref.Name, "ccc") {
		t.Fatalf("the next page: %d routines, more %v", len(rest.Objects), rest.More)
	}
}
