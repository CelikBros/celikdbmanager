package postgres

import (
	"strings"
	"testing"
)

// The import counts the ways of a sign-in that refuses a privileged user by
// asking that refusal's own check (signInWaysOf asks privileged), and words
// them for a person: every word the sign-in's check can name has the import's
// words, in the sign-in's order, and the import's own ways are other words,
// each named once and each worded.
func TestTheSignInsWaysAreTheFirstOfTheImports(t *testing.T) {
	signIn := []string{rightSuperuser, rightCreateRole, rightCreateDB, rightBypassRLS, rightReplication, rightServerFiles,
		rightPredefined, rightFunctions, rightSettings}
	if len(signInWays) != len(signIn) || len(importWays) == 0 {
		t.Fatalf("%d words for the sign-in's %d ways, %d ways of the import's own", len(signInWays), len(signIn), len(importWays))
	}
	seen := map[string]bool{}
	for i, w := range append(append([]way{}, signInWays...), importWays...) {
		if seen[w.word] || w.text == "" {
			t.Fatalf("way %d (%q) is named twice or says nothing", i, w.word)
		}
		seen[w.word] = true
		if i < len(signIn) && w.word != signIn[i] {
			t.Errorf("way %d is %q, the sign-in's word is %q", i, w.word, signIn[i])
		}
	}
	// The refusal words each way it names, a superuser alone.
	err := reachRefusal("u", []string{rightCreateDB, rightSettings, "stored_role", "a_way_not_worded"})
	for _, text := range []string{signInWays[2].text, signInWays[8].text, importWays[4].text, "a_way_not_worded"} {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("the refusal does not say %q: %v", text, err)
		}
	}
	if err := reachRefusal("u", []string{rightSuperuser, rightCreateDB, "other_database"}); strings.Contains(err.Error(), signInWays[2].text) {
		t.Errorf("a superuser is not named alone: %v", err)
	}
	if reachRefusal("u", nil) != nil {
		t.Error("a user with no way is refused")
	}
}
