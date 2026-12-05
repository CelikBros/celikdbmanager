package panel

import (
	"errors"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
)

// The connection's name is optional; given, it is checked as a saved
// connection's name is (blanks around it taken away, something left, at most
// MaxNameChars characters), and it must be UTF-8 text. A refusal names the
// field, repeats no value, and adds nothing.
func TestTheConnectionsName(t *testing.T) {
	refused := []struct {
		name  string
		value string
		limit int
	}{
		{"blanks only", " \t\n ", 0},
		{"one character too many", mark + strings.Repeat("ç", MaxNameChars+1-len(mark)), MaxNameChars},
		{"not UTF-8", mark + "\xff", 0},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, Options{})
			r := valid("app")
			r.Name = c.value
			s, err := e.reg.Register(r)
			var fe *work.FieldError
			if s != nil || !errors.As(err, &fe) || fe.Field != "name" || fe.Limit != c.limit {
				t.Fatalf("got %v, %#v; want the field \"name\" refused with the limit %d", s, err, c.limit)
			}
			if strings.Contains(err.Error(), mark) {
				t.Fatalf("the error %q repeats the value", err)
			}
			if a := e.reg.About(); a.Signins != 0 {
				t.Fatalf("a refused registration was added: %+v", a)
			}
		})
	}

	kept := []struct {
		name, value, want string
	}{
		{"none", "", ""},
		{"blanks around it", "  Main database \t", "Main database"},
		{"at its bound, in characters", "  " + strings.Repeat("ç", MaxNameChars) + " ", strings.Repeat("ç", MaxNameChars)},
	}
	for _, c := range kept {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, Options{})
			r := valid("app")
			r.Name = c.value
			s, _ := e.register(r)
			if got := s.Connection().Name; got != c.want {
				t.Fatalf("the name %q, want %q", got, c.want)
			}
		})
	}
}
