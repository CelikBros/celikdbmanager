package panel

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
)

// mark is written into the refused values, so that a test can see that no
// error repeats one.
const mark = "Qx7mark"

func repeat(n int) string { return strings.Repeat("a", n) }

// hostOf returns a valid host name of exactly n bytes (n >= 3).
func hostOf(n int) string {
	var labels []string
	for n > 0 {
		l := min(n, 63)
		if n-l == 1 { // a label of its own needs a byte and a dot
			l--
		}
		labels = append(labels, strings.Repeat("h", l))
		n -= l
		if n > 0 {
			n-- // the dot
		}
	}
	return strings.Join(labels, ".")
}

// manyValues returns n values with keys of the form fNN.
func manyValues(n int) map[string]string {
	m := map[string]string{}
	for i := range n {
		m["f"+strconv.Itoa(i)] = "x"
	}
	return m
}

// Every field of a registration is checked, and each refusal names the field
// (and the bound, for a value that is too long), repeats no value, and clears
// the caller's binding and secrets all the same.
func TestEveryFieldIsChecked(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(r *Registration)
		field string
		limit int
	}{
		{"binding missing", func(r *Registration) { r.Binding = nil }, "binding", 0},
		{"binding 31 bytes", func(r *Registration) { r.Binding = r.Binding[:31] }, "binding", 0},
		{"binding 33 bytes", func(r *Registration) { r.Binding = append(r.Binding, 1) }, "binding", 0},
		{"binding all zeros", func(r *Registration) { r.Binding = make([]byte, BindingSize) }, "binding", 0},

		{"panel session missing", func(r *Registration) { r.PanelSession = "" }, "panel_session", 0},
		{"panel session too long", func(r *Registration) { r.PanelSession = mark + repeat(MaxOpaqueBytes+1-len(mark)) }, "panel_session", MaxOpaqueBytes},
		{"panel session with a space", func(r *Registration) { r.PanelSession = mark + " x" }, "panel_session", 0},
		{"panel session with DEL", func(r *Registration) { r.PanelSession = mark + "\x7f" }, "panel_session", 0},
		{"panel session not ASCII", func(r *Registration) { r.PanelSession = mark + "é" }, "panel_session", 0},
		{"account missing", func(r *Registration) { r.Account = "" }, "account", 0},
		{"account too long", func(r *Registration) { r.Account = mark + repeat(MaxOpaqueBytes+1-len(mark)) }, "account", MaxOpaqueBytes},
		{"account with a control character", func(r *Registration) { r.Account = mark + "\x1f" }, "account", 0},

		{"origin missing", func(r *Registration) { r.Origin = "" }, "origin", 0},
		{"origin bad", func(r *Registration) { r.Origin = "https://" + mark + ".example/" }, "origin", 0},
		{"return link missing", func(r *Registration) { r.ReturnLink = "" }, "return_link", 0},
		{"return link bad", func(r *Registration) { r.ReturnLink = "javascript:" + mark }, "return_link", 0},

		{"language missing", func(r *Registration) { r.Language = "" }, "language", 0},
		{"language not the product's", func(r *Registration) { r.Language = "de" }, "language", 0},
		{"language in upper case", func(r *Registration) { r.Language = "EN" }, "language", 0},

		{"idle below the floor", func(r *Registration) { r.Idle = MinIdle - time.Second }, "idle", 0},
		{"idle above the ceiling", func(r *Registration) { r.Idle, r.Life = MaxIdle+time.Second, MaxLife }, "idle", 0},
		{"life below the floor", func(r *Registration) { r.Idle, r.Life = MinIdle, MinLife-time.Second }, "life", 0},
		{"life above the ceiling", func(r *Registration) { r.Life = MaxLife + time.Second }, "life", 0},
		{"life shorter than idle", func(r *Registration) { r.Idle, r.Life = 30*time.Minute, 30*time.Minute-time.Second }, "life", 0},

		{"driver unknown", func(r *Registration) { r.Driver = mark }, "driver", 0},
		{"driver too long", func(r *Registration) { r.Driver = mark + repeat(MaxDriverBytes+1-len(mark)) }, "driver", MaxDriverBytes},
		{"too many fields", func(r *Registration) { r.Values = manyValues(MaxFields) }, "values", MaxFields},
		{"a value's key too long", func(r *Registration) { r.Values[mark+repeat(MaxKeyBytes+1-len(mark))] = "x" }, "values", MaxKeyBytes},
		{"a value too long", func(r *Registration) { r.Values["host"] = mark + repeat(MaxValueBytes+1-len(mark)) }, "values", MaxValueBytes},
		{"a value not UTF-8", func(r *Registration) { r.Values["host"] = mark + "\xff" }, "values", 0},
		{"a value not of the form", func(r *Registration) { r.Values[mark] = "x" }, "values", 0},
		{"a value the form wants", func(r *Registration) { delete(r.Values, "user") }, "user", 0},
		{"a secret in values", func(r *Registration) { r.Values["password"] = mark }, "password", 0},
		{"a secret's key too long", func(r *Registration) { r.Secrets[mark+repeat(MaxKeyBytes+1-len(mark))] = []byte("x") }, "secrets", MaxKeyBytes},
		{"a secret too long", func(r *Registration) { r.Secrets["password"] = []byte(mark + repeat(MaxSecretBytes+1-len(mark))) }, "secrets", MaxSecretBytes},
		{"a secret not of the form", func(r *Registration) { r.Secrets[mark] = []byte("x") }, "secrets", 0},
		{"the password missing", func(r *Registration) { r.Secrets = nil }, "password", 0},
		{"the password empty", func(r *Registration) { r.Secrets["password"] = []byte{} }, "password", 0},

		{"too many databases", func(r *Registration) { r.Databases = make([]string, MaxDatabases+1) }, "databases", MaxDatabases},
		{"an empty database name", func(r *Registration) { r.Databases = []string{"app", ""} }, "databases", 0},
		{"a database name too long", func(r *Registration) { r.Databases = []string{mark + repeat(MaxDatabaseBytes+1-len(mark))} }, "databases", MaxDatabaseBytes},
		{"a database name with a control character", func(r *Registration) { r.Databases = []string{mark + "\n"} }, "databases", 0},
		{"a database name not UTF-8", func(r *Registration) { r.Databases = []string{mark + "\xc3"} }, "databases", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, Options{})
			r := valid("app")
			c.edit(&r)
			binding := append([]byte(nil), r.Binding...)
			secret := r.Secrets["password"]
			s, err := e.reg.Register(r)
			var fe *work.FieldError
			if s != nil || !errors.As(err, &fe) || fe.Field != c.field || fe.Limit != c.limit {
				t.Fatalf("got %v, %#v; want the field %q refused with the limit %d", s, err, c.field, c.limit)
			}
			text := err.Error()
			for _, never := range []string{mark, coretest.Password, hex.EncodeToString(binding), base64.RawURLEncoding.EncodeToString(binding)} {
				if never != "" && strings.Contains(text, never) {
					t.Fatalf("the error %q repeats a value", text)
				}
			}
			for _, b := range append(append([]byte(nil), r.Binding...), secret...) {
				if b != 0 {
					t.Fatal("a refused registration left the caller's binding or secret in place")
				}
			}
			if a := e.reg.About(); a.Signins != 0 {
				t.Fatalf("a refused registration was added: %+v", a)
			}
		})
	}
}

// The bounds themselves are allowed: a value exactly at its bound passes.
func TestTheBoundsThemselvesAreAllowed(t *testing.T) {
	cases := []struct {
		name string
		edit func(r *Registration)
	}{
		{"opaque values at their bound", func(r *Registration) {
			r.PanelSession, r.Account = repeat(MaxOpaqueBytes), "!~"+repeat(MaxOpaqueBytes-2)
		}},
		{"the shortest opaque values", func(r *Registration) { r.PanelSession, r.Account = "p", "a" }},
		{"the other language", func(r *Registration) { r.Language = "tr" }},
		{"idle and life at their floor", func(r *Registration) { r.Idle, r.Life = MinIdle, MinLife }},
		{"idle and life at their ceiling", func(r *Registration) { r.Idle, r.Life = MaxIdle, MaxLife }},
		{"life equal to idle", func(r *Registration) { r.Idle, r.Life = time.Hour, time.Hour }},
		{"a value at its bound", func(r *Registration) { r.Values["host"] = repeat(MaxValueBytes) }},
		{"a secret at its bound", func(r *Registration) { r.Secrets["password"] = []byte(repeat(MaxSecretBytes)) }},
		{"a secret of blanks", func(r *Registration) { r.Secrets["password"] = []byte("   ") }},
		{"no values: the form's defaults", func(r *Registration) { r.Values = map[string]string{"host": "db", "user": "app"} }},
		{"databases at their bound", func(r *Registration) {
			r.Databases = make([]string, MaxDatabases)
			for i := range r.Databases {
				r.Databases[i] = "çay " + repeat(MaxDatabaseBytes-len("çay "))
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, Options{})
			r := valid("app")
			c.edit(&r)
			if _, err := e.reg.Register(r); err != nil {
				t.Fatal(err)
			}
		})
	}
	// At their bound, the key, the driver and the number of fields pass the
	// bound and are refused by the form instead (no limit in the error).
	for name, edit := range map[string]func(r *Registration){
		"fields":      func(r *Registration) { r.Values = manyValues(MaxFields - 1) },
		"value key":   func(r *Registration) { r.Values[repeat(MaxKeyBytes)] = "x" },
		"secret key":  func(r *Registration) { r.Secrets[repeat(MaxKeyBytes)] = []byte("x") },
		"driver name": func(r *Registration) { r.Driver = repeat(MaxDriverBytes) },
	} {
		e := newEnv(t, Options{})
		r := valid("app")
		edit(&r)
		_, err := e.reg.Register(r)
		var fe *work.FieldError
		if !errors.As(err, &fe) || fe.Limit != 0 {
			t.Errorf("%s at its bound: %#v", name, err)
		}
	}
}

func TestTheOrigin(t *testing.T) {
	long := "https://" + hostOf(253) + ":65535"
	if len(long) != MaxOriginBytes {
		t.Fatalf("the long origin is %d bytes", len(long))
	}
	for _, o := range []string{
		"https://db.example", "https://db.example:8443", "https://a-b.c-d.example", "https://xn--bcher-kva.example",
		"https://localhost", "http://localhost", "http://localhost:8080", "http://127.0.0.1:9000", "http://127.9.9.9",
		"http://[::1]:8080", "http://[::1]", "https://[2001:db8::1]", "https://192.0.2.10", "https://192.0.2.10:1",
		"https://db.example:65535", "https://h.example1", "http://localhost:443", "https://db.example:80",
	} {
		if err := checkOrigin(o); err != nil {
			t.Errorf("%q refused: %v", o, err)
		}
	}
	for _, o := range []string{
		"", long + "h", "ftp://db.example", "HTTPS://db.example", "Https://db.example", "https:db.example", "https://",
		"https://DB.example", "https://db.example/", "https://db.example/path", "https://db.example?x", "https://db.example#x",
		"https://user@db.example", "https://db.example\\x", " https://db.example", "https://db.example ",
		"https://db.example:443", "http://localhost:80", "http://[::1]:80", "https://db.example:0", "https://db.example:65536",
		"https://db.example:080", "https://db.example:", "https://db.example:x", "https://db.example:123456",
		"https://db.example:1:2", "https://db.example:+1", "https://db.example:-1", "https://db.example:99999999999999999999",
		"http://db.example", "http://192.0.2.10", "http://[2001:db8::1]", "http://localhost.example",
		"https://-db.example", "https://db-.example", "https://db..example", "https://db.example.", "https://.db.example",
		"https://db_x.example", "https://127.1", "https://example.123", "https://a.0x1f", "https://010.0.0.1",
		"https://[::1", "https://[::1]x", "https://[0:0:0:0:0:0:0:1]", "https://[::FFFF:1]", "https://[::ffff:127.0.0.1]",
		"https://[fe80::1%25eth0]", "https://[192.0.2.1]", "https://::1", "https://2001:db8::1",
		"https://" + strings.Repeat("h", 64) + ".example", "https://" + hostOf(254),
	} {
		if err := checkOrigin(o); err == nil {
			t.Errorf("%q accepted", o)
		}
	}
	if err := checkOrigin(long); err != nil {
		t.Errorf("an origin at its bound: %v", err)
	}
	var fe *work.FieldError
	if err := checkOrigin(long + "5"); !errors.As(err, &fe) || fe.Limit != MaxOriginBytes {
		t.Errorf("an origin past its bound: %v", err)
	}
	if err := checkOrigin("https://" + hostOf(253)); err != nil {
		t.Errorf("a host of 253 bytes: %v", err)
	}
	// The reasons, for whoever writes the panel's side.
	for o, want := range map[string]string{
		"":                       "required",
		"https://db.example/":    "nothing after",
		"https://db.example?":    "nothing after",
		"https://db.example#":    "nothing after",
		"https://u@db.example":   "nothing after",
		"https://db.example\\":   "nothing after",
		"https://[::1]x":         "does not hold a host and port",
		"https://db.example:443": "default port",
		"https://db.example:0":   "from 1 to 65535",
		"http://db.example":      "loopback",
		"https://DB.example":     "lower-case",
		"ftp://db.example":       "must start with",
	} {
		if err := checkOrigin(o); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want a reason with %q", o, err, want)
		}
	}
}

func TestTheReturnLink(t *testing.T) {
	long := "https://panel.example/" + repeat(MaxReturnLinkBytes-len("https://panel.example/"))
	for _, l := range []string{
		"https://panel.example", "https://panel.example/", "https://panel.example:8443/a/b?x=1&y=%20#top",
		"https://[2001:db8::1]/x", "https://192.0.2.1:443/x", "https://panel.example/~u/(a)!$'*+,;=:@x",
		"https://panel.example?x=1", "https://panel.example#f", "https://panel.example/%Af", long,
	} {
		if err := checkReturnLink(l); err != nil {
			t.Errorf("%q refused: %v", l, err)
		}
	}
	var fe *work.FieldError
	if err := checkReturnLink(long + "a"); !errors.As(err, &fe) || fe.Limit != MaxReturnLinkBytes {
		t.Errorf("a return link past its bound: %v", err)
	}
	for l, want := range map[string]string{
		"":                           "required",
		"https://u@panel.example/":   "user name",
		"https://u:p@panel.example/": "user name",
		"https://panel.example/%zz":  "escape",
		"https://panel.example/ ":    "character",
		"http://panel.example/":      "must start with",
		"https://panel.example:0/":   "host",
		"https://Panel.example/":     "host",
	} {
		if err := checkReturnLink(l); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want a reason with %q", l, err, want)
		}
	}
	for _, l := range []string{
		"", long + "a", "http://panel.example/", "javascript:alert(1)", "data:text/html,x", "file:///etc/x",
		"HTTPS://panel.example", "//panel.example/x", "/relative", "panel.example", "https:/panel.example",
		"https://panel.example/a b", "https://panel.example/\"x", "https://panel.example/<x>", "https://panel.example/`x",
		"https://panel.example\\@evil.example", "https://user@panel.example/", "https://user:pw@panel.example",
		"https://panel.example/%zz", "https://panel.example/%z0", "https://panel.example/%0z", "https://panel.example/%4", "https://panel.example/%", "https://panel.example/é",
		"https://panel.example/\n", "https://panel.example/\x00", "https://", "https://:443/x", "https://panel.example:0/",
		"https://panel.example:99999/", "https://Panel.example/", "https://panel.example:/x", "https:///x",
		"https://[::1/x", "https://panel.example{x}", "https://panel.example/|", "https://panel.example/^",
	} {
		if err := checkReturnLink(l); err == nil {
			t.Errorf("%q accepted", l)
		}
	}
}

// checkHost on its own: a host that opens a bracket must close it (its
// callers split a host from its port so that it always does).
func TestCheckHostWantsTheClosingBracket(t *testing.T) {
	for _, h := range []string{"[::1", "[", "[::"} {
		if _, ok := checkHost(h); ok {
			t.Errorf("%q accepted", h)
		}
	}
	if loopback, ok := checkHost("[::1]"); !ok || !loopback {
		t.Error("[::1] is not a loopback host")
	}
}

// New refuses options it cannot work with, and takes the defaults for zero.
func TestTheOptions(t *testing.T) {
	e := newEnv(t, Options{})
	if _, err := New(Options{}); !errors.Is(err, ErrOptions) {
		t.Fatalf("no drivers: %v", err)
	}
	for _, o := range []Options{
		{MaxSignins: -1}, {MaxPerAccount: -1}, {MaxPerPanelSession: -1},
		{MaxSignins: MaxCap + 1}, {MaxPerAccount: MaxCap + 1}, {MaxPerPanelSession: MaxCap + 1},
	} {
		o.Drivers = e.drvs
		if _, err := New(o); !errors.Is(err, ErrOptions) {
			t.Errorf("%+v: %v", o, err)
		}
	}
	a := e.reg.About()
	if a.MaxSignins != DefaultMaxSignins || a.MaxPerAccount != DefaultMaxPerAccount || a.MaxPerPanelSession != DefaultMaxPerPanelSession {
		t.Fatalf("the defaults: %+v", a)
	}
	r, err := New(Options{Drivers: e.drvs, MaxSignins: MaxCap, MaxPerAccount: 1, MaxPerPanelSession: 2})
	if err != nil {
		t.Fatal(err)
	}
	if a := r.About(); a.MaxSignins != MaxCap || a.MaxPerAccount != 1 || a.MaxPerPanelSession != 2 {
		t.Fatalf("the caps given: %+v", a)
	}
	// Without a clock the registry reads the system's.
	s, err := r.Register(valid("app"))
	if err != nil || s.Remaining() <= 14*time.Minute {
		t.Fatalf("with the system's clock: %v %v", s, err)
	}
	r.EndAll()
}

// The databases a registration lists are the only ones its sign-in may reach:
// at least one is required, and where the driver's form names the database
// the connection is made to, the list must hold it.
func TestTheListOfDatabasesIsRequiredAndHoldsTheConnectionsDatabase(t *testing.T) {
	e := newEnv(t, Options{})
	refused := func(name string, edit func(*Registration)) {
		t.Helper()
		r := valid("app")
		edit(&r)
		_, err := e.reg.Register(r)
		var fe *work.FieldError
		if !errors.As(err, &fe) || fe.Field != "databases" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	refused("no list", func(r *Registration) { r.Databases = nil })
	refused("an empty list", func(r *Registration) { r.Databases = []string{} })
	refused("the connection's database outside the list", func(r *Registration) { r.Values["database"] = "other" })
	r := valid("app")
	r.Values["database"] = "shop"
	s, _ := e.register(r)
	if got := s.Databases(); len(got) != 1 || got[0] != "shop" {
		t.Fatalf("databases: %v", got)
	}
	e.register(valid("app")) // no database named by the connection: the list alone
}
