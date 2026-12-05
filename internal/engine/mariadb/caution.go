package mariadb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The caution (engine.Caution) of this driver is narrow: a view made SQL
// SECURITY INVOKER whose definer is another account than the reader's.
//
// A view's SQL SECURITY says whose rights a read of it runs under: "SQL
// SECURITY INVOKER" checks the rights of the user who reads, and the
// functions the view calls run as that user where they are SQL SECURITY
// INVOKER themselves ("CREATE VIEW", "Stored Routine Privileges", MariaDB).
// So whoever reads another account's INVOKER view runs, with their own
// rights, what that account wrote (the control of the structure design's
// proven SQL, §10, run on the lab's 11.8.9: root reading another account's
// INVOKER view ran that account's function as root; its DEFINER view ran it
// as that account). A base table runs nothing of another account's on a
// read: a stored function cannot stand in a generated column, a DEFAULT or a
// CHECK, and MariaDB has no index on an expression (run so too).
//
// information_schema.VIEWS gives SECURITY_TYPE and DEFINER of every view the
// reader holds some right on, also without SHOW VIEW ("Information Schema
// VIEWS Table"; the proven SQL, §11: an account with SELECT on the views alone
// saw both); CURRENT_USER() is the account the server checks the reader's
// rights as, in the same user@host form ("CURRENT_USER").
//
// Not covered, known: a DEFINER or INVOKER view of the reader's own over
// another account's INVOKER view (MariaDB has no table of which views a view
// reads: no VIEW_TABLE_USAGE, the proven SQL, §10); and a view dropped and made
// again by its definer between the check and the read, which no lock of the
// read holds off.

// reasonInvokerView is the reason of this driver's caution, a text it ships.
const reasonInvokerView engine.Text = "mariadb.caution.invoker_view"

// viewCaution reads the caution of a view, or nil.
func (s *session) viewCaution(ctx context.Context, p *pinned, db, name string) (*engine.Caution, error) {
	var security, definer, user string
	found, err := p.read(ctx, `SELECT SECURITY_TYPE, DEFINER, CURRENT_USER() FROM information_schema.VIEWS
		WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME"),
		[]any{db, db, name, name}, &security, &definer, &user)
	if err != nil || !found || security != "INVOKER" || definer == user {
		return nil, err
	}
	owners := []string{}
	if definer != "" && len(definer) <= engine.CautionOwnerBytes {
		owners = append(owners, definer)
	}
	sum := sha256.Sum256([]byte(db + "\x00" + name + "\x00" + security + "\x00" + definer))
	return &engine.Caution{Owners: owners, Reason: reasonInvokerView, Token: hex.EncodeToString(sum[:16])}, nil
}

// errCaution refuses a read that a caution applies to.
func errCaution(c *engine.Caution) error {
	return &engine.Error{Code: engine.CodeCaution, Position: -1, Caution: c,
		Message: "reading this view runs, with your rights, what another account wrote; it is read only once the caution is acknowledged"}
}
