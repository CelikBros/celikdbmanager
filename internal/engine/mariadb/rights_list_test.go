package mariadb

import (
	"slices"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The ways a sign-in that refuses a privileged user names are the first ways
// the import's check names, in the sign-in's order, and the import adds one of
// its own after them: one list for both (importReach asks grants.privileged,
// the sign-in's own reading of the grants, grantsChecked).
func TestTheSignInsWaysAreTheFirstOfTheImports(t *testing.T) {
	for name, g := range map[string]grants{
		"nothing":                        {},
		"a global right":                 {global: true},
		"a right on the server's own":    {named: []grant{{level: "schema", schema: "mysql", system: true}}},
		"a role":                         {role: true},
		"a proxy grant":                  {proxy: true},
		"every way":                      {global: true, role: true, proxy: true, unread: "x"},
		"a line not read":                {unread: "GRANT"},
		"the grants of other accounts":   {other: true},
		"a server's database shown":      {shown: []grant{{level: "shown", schema: "sys", system: true}}},
		"the database's own":             {named: []grant{{level: "schema", schema: `d\_b`}}},
		"another database":               {named: []grant{{level: "table", schema: "other"}}},
		"the right to grant on its own":  {named: []grant{{level: "schema", schema: `d\_b`}}, option: true},
		"another database shown":         {shown: []grant{{level: "shown", schema: "other"}}},
		"its own database shown":         {shown: []grant{{level: "shown", schema: "d_b"}}},
		"a pattern that takes in others": {named: []grant{{level: "schema", schema: "d_b"}}},
	} {
		var signIn []string
		if err := g.privileged(); err != nil {
			ee, ok := err.(*engine.Error)
			if !ok || ee.Code != engine.CodePrivileged {
				t.Fatalf("%s: %v", name, err)
			}
			signIn = ee.Details
		}
		got := importReach(g, "d_b")
		if !slices.Equal(got[:min(len(signIn), len(got))], signIn) {
			t.Errorf("%s: the import names %v, the sign-in %v", name, got, signIn)
		}
		own := got[len(signIn):]
		if len(own) > 1 || len(own) == 1 && own[0] != rightBeyond {
			t.Errorf("%s: the import's own ways: %v", name, own)
		}
		// A way of a sign-in reaches beyond any one database.
		if len(signIn) > 0 && len(own) == 0 {
			t.Errorf("%s: a privileged account is taken by the import's own way: %v", name, got)
		}
	}
	for _, w := range []string{rightGlobal, rightSystem, rightRole, rightProxy} {
		if w == rightBeyond {
			t.Fatalf("the import's own word %q is a sign-in's", w)
		}
	}
}
