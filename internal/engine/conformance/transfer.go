package conformance

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// transferCalls are the four methods of engine.Transfers asked for the
// database of place (its first name), an export also naming table.
func transferCalls(ctx context.Context, tr engine.Transfers, place engine.Path, table engine.Ref) map[string]func() error {
	db := place[:1]
	imp := engine.ImportRequest{Database: db, Nonce: "Conformance1", TimeLimit: time.Minute}
	return map[string]func() error{
		"export": func() error {
			_, err := tr.Export(ctx, engine.ExportRequest{Database: db, Content: engine.ContentBoth})
			return err
		},
		"export of a table": func() error {
			_, err := tr.Export(ctx, engine.ExportRequest{Database: db, Tables: []engine.Ref{table}, Content: engine.ContentBoth})
			return err
		},
		"inspection": func() error {
			_, err := tr.Inspect(ctx, imp, strings.NewReader("CREATE TABLE refused (n integer);\n"))
			return err
		},
		"import": func() error {
			_, err := tr.Import(ctx, imp)
			return err
		},
		"stop of an import": func() error { return tr.StopImport(ctx, imp) },
	}
}

// openFresh signs in as l under o, waiting while the engine still counts a
// connection the previous session closed against the user's limit of one.
func openFresh(t *testing.T, h Harness, l Login, o engine.OpenOptions) engine.Session {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s, err := engine.OpenWith(context.Background(), h.Driver, l.Target, l.Secrets, o)
		if err == nil {
			t.Cleanup(func() { _ = s.Close() })
			return s
		}
		if engine.CodeOf(err) != engine.CodeConnectionLimit || time.Now().After(deadline) {
			t.Fatalf("sign-in with %+v: %v", o, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// transferUnderOptions proves what engine.Transfers says of a sign-in's
// options, whoever calls the methods. Held to a budget of connections, the
// session offers neither export nor import, and each method refuses with
// engine.CodeNotSupported (a database outside its list is still answered
// engine.CodeDatabaseNotListed first). Bound to a list without a budget, it
// offers what a session without options offers, refuses a database or a table
// outside the list with engine.CodeDatabaseNotListed, and works in the listed
// one. Throughout, the user holds no second connection to the server (the
// engine itself lets it hold one). A driver that declares neither feature is
// not asked.
func transferUnderOptions(t *testing.T, h Harness, f BudgetFixture) {
	ctx := context.Background()
	decl := h.Driver.Declaration()
	if decl[engine.TransferExport].Support == engine.NotSupported && decl[engine.TransferImport].Support == engine.NotSupported {
		t.Log("the driver declares neither export nor import")
		return
	}
	features := []engine.Feature{engine.TransferExport, engine.TransferImport}
	scopeDB := f.Scope[:1]
	inScope := engine.Ref{Path: f.Scope, Kind: engine.KindTable, Name: "budget_rows"}
	inOther := engine.Ref{Path: f.Other, Kind: engine.KindTable, Name: "budget_rows"}
	// The sign-ins bound to a list of Scope's database are Inside's where the
	// fixture gives it (a driver that refuses Limited bound to that list, as
	// Budget's own listed sign-ins do), Limited's otherwise.
	in, sessions := f.Limited, f.Sessions
	if f.Inside.Target.Driver != "" {
		in, sessions = f.Inside, f.InsideSessions
	}
	watch := sample(sessions)

	plain := openFresh(t, h, in, engine.OpenOptions{})
	offered := make(map[engine.Feature]bool)
	for _, id := range features {
		offered[id] = plain.Features().Has(id)
	}
	_ = plain.Close()

	held := openFresh(t, h, in, engine.OpenOptions{Connections: 1, Wait: budgetWait, Databases: []string{scopeDB[0]}})
	for _, id := range features {
		if a, _ := held.Features().Answer(id); held.Features().Has(id) || a.Support != engine.NotSupported {
			t.Fatalf("a session held to a budget offers %s: %+v", id, a)
		}
	}
	tr, ok := held.(engine.Transfers)
	if !ok {
		t.Fatal("the driver declares a transfer, and its session has no transfers (engine.Transfers)")
	}
	for name, call := range transferCalls(ctx, tr, f.Scope, inScope) {
		wantCode(t, name+" under a budget", call(), engine.CodeNotSupported)
	}
	for name, call := range transferCalls(ctx, tr, f.Other, inOther) {
		wantCode(t, name+" under a budget, in a database outside the list", call(), engine.CodeDatabaseNotListed)
	}
	_ = held.Close()

	listed := openFresh(t, h, in, engine.OpenOptions{Databases: []string{scopeDB[0]}})
	for _, id := range features {
		if listed.Features().Has(id) != offered[id] {
			t.Fatalf("a session bound to a list answers %s otherwise than one without options (%v)", id, offered[id])
		}
	}
	ltr := listed.(engine.Transfers)
	for name, call := range transferCalls(ctx, ltr, f.Other, inOther) {
		wantCode(t, name+" in a database outside the list", call(), engine.CodeDatabaseNotListed)
	}
	_, err := ltr.Export(ctx, engine.ExportRequest{Database: scopeDB, Tables: []engine.Ref{inScope, inOther}, Content: engine.ContentBoth})
	wantCode(t, "an export of the listed database naming a table outside the list", err, engine.CodeDatabaseNotListed)
	if offered[engine.TransferExport] {
		if _, err := ltr.Export(ctx, engine.ExportRequest{Database: scopeDB, Tables: []engine.Ref{inScope}, Content: engine.ContentBoth}); err != nil {
			t.Fatalf("an export of the listed database: %v", err)
		}
	}
	if offered[engine.TransferImport] {
		imp := engine.ImportRequest{Database: scopeDB, Nonce: "Conformance1", TimeLimit: time.Minute}
		if _, err := ltr.Inspect(ctx, imp, strings.NewReader("CREATE TABLE inspected (n integer);\n")); err != nil {
			t.Fatalf("an inspection for the listed database: %v", err)
		}
	}
	_ = listed.Close()
	if most := watch.end(); most > 1 {
		t.Fatalf("the user held %d sessions", most)
	}
}
