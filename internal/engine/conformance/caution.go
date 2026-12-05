package conformance

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// CautionCase is one relation whose caution (engine.Relation.Caution) the
// suite checks (Harness.Cautions, CheckCautions).
type CautionCase struct {
	Name string
	Ref  engine.Ref
	// Owners are the owners the caution must name, in the order of
	// engine.NameLess; nil when no caution may apply. An empty, non-nil
	// list asks for a caution that names nobody.
	Owners []string
	// Reason, when set, is the reason the caution must give.
	Reason engine.Text
	// Change, when set, changes what a read of the relation reaches, so that
	// the token the person acknowledged no longer names what would be read.
	// It runs after a read with the token succeeded; the same token must
	// then be refused, and the new one read.
	Change func(t *testing.T)
}

// CheckCautions checks each case on the session: the description carries the
// caution the case asks for, or none; a Read and a Count without the caution's
// token are refused with engine.CodeCaution and carry the same caution; with
// the token they are answered; and after the case's Change the old token is
// refused again. An estimate the engine answers from its own figures needs no
// token. Where no caution applies, a read without a token is answered.
func CheckCautions(t *testing.T, d engine.Driver, s engine.Session, cases []CautionCase) {
	ctx := context.Background()
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			rel, err := s.Describe(ctx, c.Ref)
			if err != nil {
				t.Fatalf("describing %q: %v", c.Ref.Name, err)
			}
			if err := engine.CheckCaution(d, rel.Caution); err != nil {
				t.Fatalf("the caution of %q: %v", c.Ref.Name, err)
			}
			if c.Owners == nil {
				if rel.Caution != nil {
					t.Fatalf("%q has the caution %+v, want none", c.Ref.Name, *rel.Caution)
				}
				if err := readAll(s, c.Ref, ""); err != nil {
					t.Fatalf("reading %q without a caution: %v", c.Ref.Name, err)
				}
				if err := countAll(s, c.Ref, ""); err != nil {
					t.Fatalf("counting %q without a caution: %v", c.Ref.Name, err)
				}
				return
			}
			if rel.Caution == nil {
				t.Fatalf("%q has no caution, want one naming %q", c.Ref.Name, c.Owners)
			}
			got := *rel.Caution
			if !reflect.DeepEqual(nonNilNames(got.Owners), nonNilNames(c.Owners)) || got.OwnersCut {
				t.Errorf("the caution of %q names %q (cut %v), want %q", c.Ref.Name, got.Owners, got.OwnersCut, c.Owners)
			}
			if c.Reason != "" && got.Reason != c.Reason {
				t.Errorf("the caution of %q gives the reason %q, want %q", c.Ref.Name, got.Reason, c.Reason)
			}
			refused(t, d, "a read without the token", readAll(s, c.Ref, ""), got.Token)
			refused(t, d, "a count without the token", countAll(s, c.Ref, ""), got.Token)
			refused(t, d, "a read with another token", readAll(s, c.Ref, got.Token+"0"), got.Token)
			if err := readAll(s, c.Ref, got.Token); err != nil {
				t.Fatalf("reading %q with the caution's token: %v", c.Ref.Name, err)
			}
			if err := countAll(s, c.Ref, got.Token); err != nil {
				t.Fatalf("counting %q with the caution's token: %v", c.Ref.Name, err)
			}
			if c.Change == nil {
				return
			}
			c.Change(t)
			now := refused(t, d, "a read with the token after the change", readAll(s, c.Ref, got.Token), "")
			refused(t, d, "a count with the token after the change", countAll(s, c.Ref, got.Token), "")
			if now == nil {
				return
			}
			if now.Token == got.Token {
				t.Fatalf("the token of %q did not change with what the read reaches", c.Ref.Name)
			}
			if err := readAll(s, c.Ref, now.Token); err != nil {
				t.Fatalf("reading %q with the new token: %v", c.Ref.Name, err)
			}
		})
	}
}

// refused fails the test unless err refuses a read for its caution, with a
// caution that holds to the contract and, when token is set, has that token.
// It returns the caution the refusal carried.
func refused(t *testing.T, d engine.Driver, what string, err error, token string) *engine.Caution {
	t.Helper()
	var e *engine.Error
	if !errors.As(err, &e) || e.Code != engine.CodeCaution {
		t.Errorf("%s: %v, want code %q", what, err, engine.CodeCaution)
		return nil
	}
	if e.Caution == nil {
		t.Errorf("%s: refused without the caution", what)
		return nil
	}
	if err := engine.CheckCaution(d, e.Caution); err != nil {
		t.Errorf("%s: the caution of the refusal: %v", what, err)
	}
	if token != "" && e.Caution.Token != token {
		t.Errorf("%s: the refusal carries the token %q, the description gave %q", what, e.Caution.Token, token)
	}
	return e.Caution
}

// readAll reads every row a page holds, with the acknowledgement given.
func readAll(s engine.Session, ref engine.Ref, ack string) error {
	ctx := context.Background()
	rows, err := s.Read(ctx, engine.ReadRequest{Relation: ref, Acknowledged: ack, Limits: Limits})
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next(ctx) {
	}
	return rows.Err()
}

// countAll counts the rows, with the acknowledgement given.
func countAll(s engine.Session, ref engine.Ref, ack string) error {
	_, err := s.Count(context.Background(), engine.CountRequest{Relation: ref, Acknowledged: ack, Limits: Limits})
	return err
}

func nonNilNames(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}
