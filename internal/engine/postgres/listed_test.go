package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The session's own pools keep to the sign-in's list, beneath every method's
// own check (listed.go): a pool for a database outside the list is refused
// before anything is sent, and one for a listed database is made.
func TestTheSessionsPoolsKeepToTheList(t *testing.T) {
	env := lab(t)
	ctx := context.Background()
	s, err := engine.OpenWith(ctx, New(), network(env, env["USER"], tlsOff), password(env["PASSWORD"]),
		engine.OpenOptions{Databases: []string{"postgres"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ps := s.(*session)
	_, err = ps.pool(ctx, "template1")
	var ee *engine.Error
	if !errors.As(err, &ee) || ee.Code != engine.CodeDatabaseNotListed {
		t.Fatalf("a pool for a database outside the list: %v", err)
	}
	if _, err := ps.pool(ctx, "postgres"); err != nil {
		t.Fatalf("a pool for the listed database: %v", err)
	}
}
