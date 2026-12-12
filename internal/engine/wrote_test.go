package engine

import (
	"strconv"
	"strings"
	"testing"
)

// TestWroteAsksForWhatItRemembers: a remembered text is unknown when it was
// classed a read or a change of the session, and keeps any other class; a text
// not remembered keeps its class; the oldest is forgotten past MaxWrote.
func TestWroteAsksForWhatItRemembers(t *testing.T) {
	var w Wrote
	if w.Class("SELECT f()", EffectRead) != EffectRead {
		t.Fatal("a text not remembered changed its class")
	}
	w.Add("SELECT f()")
	w.Add("SELECT f()")
	for e, want := range map[Effect]Effect{
		EffectRead: EffectUnknown, EffectSession: EffectUnknown, EffectWrite: EffectWrite,
		EffectDestructive: EffectDestructive, EffectUnknown: EffectUnknown,
	} {
		if got := w.Class("SELECT f()", e); got != want {
			t.Errorf("a remembered text classed %v: %v, want %v", e, got, want)
		}
	}
	if w.Class("SELECT f() ", EffectRead) != EffectRead {
		t.Error("another text is taken for the remembered one")
	}
	for i := range MaxWrote {
		w.Add("SELECT " + strconv.Itoa(i))
	}
	if w.Has("SELECT f()") {
		t.Error("the oldest text is still remembered past MaxWrote")
	}
	if !w.Has("SELECT 0") || !w.Has("SELECT "+strconv.Itoa(MaxWrote-1)) {
		t.Error("a text within MaxWrote is forgotten")
	}
	if len(w.order) != MaxWrote || len(w.set) != MaxWrote {
		t.Errorf("holds %d and %d texts, want %d", len(w.order), len(w.set), MaxWrote)
	}
	var none *Wrote
	if none.Has("x") {
		t.Error("a nil Wrote remembers")
	}
	e := ReadWrote("cannot execute INSERT in a read-only transaction", "25006")
	if e.Code != CodeStatement || e.State != "25006" || !strings.Contains(e.Message, "nothing was changed") ||
		!strings.Contains(e.Message, "cannot execute INSERT") || len(e.Details) != 1 || e.Details[0] != DetailReadWrote {
		t.Errorf("ReadWrote: %+v", e)
	}
}
