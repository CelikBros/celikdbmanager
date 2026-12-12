package standalone

import (
	"encoding/base64"
	"fmt"
	"slices"
	"testing"
)

// LookupAny finds the session when any one of the cookies and the page key are
// its own, wherever that cookie stands among others, and in no other case.
func TestLookupAnyFindsTheSessionAmongOtherCookies(t *testing.T) {
	a, clock := newAuth(t)
	creds, s, err := setUp(a, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	other := func(i int) string {
		return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%032d", i))
	}
	var many []string
	for i := range 1000 {
		many = append(many, other(i))
	}
	for name, cookies := range map[string][]string{
		"alone":        {creds.Cookie},
		"first":        append([]string{creds.Cookie}, many...),
		"last":         append(slices.Clone(many), creds.Cookie),
		"among junk":   {"", "x", creds.PageKey, creds.Cookie + "A", creds.Cookie},
		"twice":        {creds.Cookie, creds.Cookie},
		"in the midst": append(append(slices.Clone(many[:500]), creds.Cookie), many[500:]...),
	} {
		if got := a.LookupAny(slices.Values(cookies), creds.PageKey); got != s {
			t.Errorf("%s: the session was not found", name)
		}
	}
	for name, c := range map[string]struct {
		cookies []string
		page    string
	}{
		"only other cookies":         {many, creds.PageKey},
		"no cookies":                 {nil, creds.PageKey},
		"no page key":                {[]string{creds.Cookie}, ""},
		"a wrong page key":           {[]string{creds.Cookie}, other(7)},
		"the page key as the cookie": {[]string{creds.PageKey}, creds.PageKey},
		"the cookie as the page key": {[]string{creds.Cookie}, creds.Cookie},
		"a cookie cut short":         {[]string{creds.Cookie[:42]}, creds.PageKey},
		"a page key one longer":      {[]string{creds.Cookie}, creds.PageKey + "A"},
	} {
		if a.LookupAny(slices.Values(c.cookies), c.page) != nil {
			t.Errorf("%s: a session was found", name)
		}
	}
	// Past the idle limit, the session is ended there, as Lookup does.
	clock.Add(IdleLimit)
	if a.LookupAny(slices.Values([]string{creds.Cookie}), creds.PageKey) != nil || !s.Ended() {
		t.Fatal("an idle session was found")
	}
}

// hashOf allocates nothing, so that many cookies cost nothing in memory.
func TestHashOfAllocatesNothing(t *testing.T) {
	value := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if allocs := testing.AllocsPerRun(100, func() { _, _ = hashOf(value) }); allocs != 0 {
		t.Fatalf("hashOf allocates %.0f times", allocs)
	}
	if _, ok := hashOf(value); !ok {
		t.Fatal("a well-formed value was refused")
	}
}
