package panel

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The bounds of a registration. Every value is checked against them before
// anything else is done with it, and before the registry's lock is taken.
const (
	// BindingSize is the size of a binding: 32 random bytes the panel makes.
	BindingSize = 32

	// MaxOpaqueBytes bounds the panel-session value and the account
	// identifier. Both are opaque to the tool: 1 to 128 printable ASCII
	// characters, no space (a hash in hex or base64 fits easily).
	MaxOpaqueBytes = 128

	// MaxOriginBytes bounds the origin: "https://", a host name of at most
	// 253 bytes (RFC 1035, section 2.3.4, in text) and ":65535".
	MaxOriginBytes = len("https://") + 253 + len(":65535")
	// MaxReturnLinkBytes bounds the return link.
	MaxReturnLinkBytes = 2048

	// MinIdle and MaxIdle bound the idle limit. The page sends the presence
	// report at most once a minute (web/src/lib/presence.ts, PRESENCE_GAP_MS),
	// so an idle limit of a minute or less could end the sign-in of a person
	// at work; two minutes is the floor.
	MinIdle = 2 * time.Minute
	MaxIdle = 4 * time.Hour
	// MinLife and MaxLife bound the life limit. The life limit is never
	// shorter than the idle limit (see Register).
	MinLife = MinIdle
	MaxLife = 24 * time.Hour

	// The connection's bounds, the same as the stand-alone store's for a
	// saved connection: the most fields (values and secrets together), the
	// longest value and the longest secret. A field's key and the driver's
	// identifier are bounded too; a form's keys are short.
	MaxFields      = 64
	MaxKeyBytes    = 64
	MaxValueBytes  = 1024
	MaxSecretBytes = 4096
	MaxDriverBytes = 64

	// MaxNameChars bounds the connection's name, in characters, without
	// its surrounding blanks: the bound of a saved connection's name in the
	// stand-alone way (the HTTP side's nameLength, whose tests hold the two
	// equal).
	MaxNameChars = 200

	// MaxDatabases bounds the list of databases (display only), and
	// MaxDatabaseBytes each name in it.
	MaxDatabases     = 256
	MaxDatabaseBytes = 255
)

// ErrBindingInUse refuses a registration whose binding is the binding of a
// sign-in that is alive.
var ErrBindingInUse = errors.New("a sign-in with this binding is alive already")

// Cap names one of the caps on the number of sign-ins.
type Cap string

// The caps.
const (
	CapAll          Cap = "all"
	CapAccount      Cap = "account"
	CapPanelSession Cap = "panel_session"
)

// CapError refuses a registration that would pass a cap. Nothing else is
// ended for it: the panel tells the person, who may end another sign-in.
type CapError struct {
	Cap   Cap
	Limit int
}

func (e *CapError) Error() string {
	switch e.Cap {
	case CapAccount:
		return fmt.Sprintf("this account has %d sign-ins alive, the most it may have", e.Limit)
	case CapPanelSession:
		return fmt.Sprintf("this panel session has %d sign-ins alive, the most it may have", e.Limit)
	}
	return fmt.Sprintf("%d sign-ins are alive, the most the program holds", e.Limit)
}

// fieldError is a refusal of one field of a registration. It is the work
// package's FieldError, which the HTTP side already answers: it names the
// field and never repeats its value.
func fieldError(field, format string, args ...any) *work.FieldError {
	return &work.FieldError{Field: field, Message: fmt.Sprintf(format, args...)}
}

func tooLong(field string, limit int) *work.FieldError {
	return &work.FieldError{Field: field, Message: fmt.Sprintf("the field %q is longer than %d bytes", field, limit), Limit: limit}
}

// hashBinding checks a binding and returns its SHA-256. A binding of all
// zeros is refused: it is no random value, only a value never set.
func hashBinding(binding []byte) (Hash, error) {
	if len(binding) != BindingSize {
		return Hash{}, fieldError("binding", `the field "binding" must be exactly %d bytes`, BindingSize)
	}
	var zero byte
	for _, b := range binding {
		zero |= b
	}
	if zero == 0 {
		return Hash{}, fieldError("binding", `the field "binding" is all zeros`)
	}
	return sha256.Sum256(binding), nil
}

// checkOpaque checks the panel-session value or the account identifier.
func checkOpaque(field, v string) error {
	if v == "" {
		return fieldError(field, "the field %q is required", field)
	}
	if len(v) > MaxOpaqueBytes {
		return tooLong(field, MaxOpaqueBytes)
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return fieldError(field, "the field %q may hold only printable ASCII characters without spaces", field)
		}
	}
	return nil
}

// checkHost checks a host as a browser writes it in an origin (the URL
// standard browsers follow, section "host serializing"): a lower-case DNS name, an IPv4 address in
// dotted decimal, or an IPv6 address in brackets in its shortest form. Any
// other spelling would never equal what the browser sends, so it is refused
// rather than taken for the same host. It reports whether the host is a
// loopback one: localhost, 127.0.0.0/8 or ::1.
func checkHost(h string) (loopback, ok bool) {
	if strings.HasPrefix(h, "[") {
		if !strings.HasSuffix(h, "]") {
			return false, false
		}
		inner := h[1 : len(h)-1]
		a, err := netip.ParseAddr(inner)
		if err != nil || !a.Is6() || a.Is4In6() || a.Zone() != "" || a.String() != inner {
			return false, false
		}
		return a.IsLoopback(), true
	}
	// A host without brackets holds no colon (see splitHostPort), so what
	// parses here is an IPv4 address in dotted decimal, which netip takes only
	// in its one spelling (four decimal parts, no leading zero).
	if a, err := netip.ParseAddr(h); err == nil {
		return a.IsLoopback(), true
	}
	if h == "" || len(h) > 253 {
		return false, false
	}
	labels := strings.Split(h, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false, false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false, false
			}
		}
	}
	// A name whose last label is a number is read by a browser as an IPv4
	// address (the same standard, "ends in a number"), never as a name.
	last := labels[len(labels)-1]
	if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") {
		return false, false
	}
	return h == "localhost", true
}

// splitHostPort splits "host" or "host:port" (a host in brackets for IPv6).
// The port is "" when there is none.
func splitHostPort(hostport string) (host, port string, ok bool) {
	if strings.HasPrefix(hostport, "[") {
		end := strings.IndexByte(hostport, ']')
		if end < 0 {
			return "", "", false
		}
		host, rest := hostport[:end+1], hostport[end+1:]
		if rest == "" {
			return host, "", true
		}
		if !strings.HasPrefix(rest, ":") {
			return "", "", false
		}
		return host, rest[1:], true
	}
	host, port, found := strings.Cut(hostport, ":")
	if found && port == "" {
		return "", "", false
	}
	return host, port, true
}

// portNumber returns a port written in decimal without a leading zero, from 1
// to 65535, or 0.
func portNumber(p string) int {
	if p == "" || p[0] == '0' || strings.Trim(p, "0123456789") != "" {
		return 0
	}
	// Digits only, so Atoi fails only past its range, and then gives the
	// largest int, which is past 65535 too.
	n, _ := strconv.Atoi(p)
	if n > 65535 {
		return 0
	}
	return n
}

// checkOrigin checks the one origin the person's browser uses for the tool:
// "https://host" or "https://host:port", or the same with "http://" for a
// loopback host only, with nothing after it, written as a browser writes the
// Origin header (RFC 6454, section 6.1, and the URL standard): the scheme and
// host in lower case, and no port where it is the scheme's default (443,
// 80), since the browser leaves the default port out. The HTTP side then
// compares a request's Origin header with it exactly.
func checkOrigin(o string) error {
	const field = "origin"
	if o == "" {
		return fieldError(field, `the field "origin" is required`)
	}
	if len(o) > MaxOriginBytes {
		return tooLong(field, MaxOriginBytes)
	}
	var rest string
	var secure bool
	switch {
	case strings.HasPrefix(o, "https://"):
		rest, secure = o[len("https://"):], true
	case strings.HasPrefix(o, "http://"):
		rest = o[len("http://"):]
	default:
		return fieldError(field, `the field "origin" must start with "https://"`)
	}
	if strings.ContainsAny(rest, "/?#@\\") {
		return fieldError(field, `the field "origin" must be a scheme, a host and a port, with nothing after them`)
	}
	host, port, ok := splitHostPort(rest)
	if !ok {
		return fieldError(field, `the field "origin" does not hold a host and port`)
	}
	if port != "" {
		n := portNumber(port)
		if n == 0 {
			return fieldError(field, `the field "origin" holds a port that is not a number from 1 to 65535`)
		}
		if secure && n == 443 || !secure && n == 80 {
			return fieldError(field, `the field "origin" names the scheme's default port, which a browser leaves out`)
		}
	}
	loopback, ok := checkHost(host)
	if !ok {
		return fieldError(field, `the field "origin" holds a host that is not a lower-case name or an address`)
	}
	if !secure && !loopback {
		return fieldError(field, `the field "origin" may use "http://" only for a loopback host`)
	}
	return nil
}

// uriByte reports whether a byte may appear in a return link as it is: the
// characters RFC 3986 allows in a URI (unreserved, reserved and "%"). No
// space, no quote, no angle bracket, no backslash and nothing outside ASCII:
// a browser would encode them anyway, and refusing them keeps the link inert
// wherever it is written.
func uriByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("-._~:/?#[]@!$&'()*+,;=%", c) >= 0
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// checkReturnLink checks the link the screens show as "back to the panel".
// What is allowed: an absolute link that starts with "https://" in lower case,
// then a host as checkHost takes it and an optional port, then any path,
// query and fragment written with the characters of RFC 3986 only, every "%"
// starting a two-digit escape. No user name or password in it. So no other
// scheme (no script, data or file link) and no link that a browser would
// read relative to the tool's own page.
func checkReturnLink(link string) error {
	const field = "return_link"
	if link == "" {
		return fieldError(field, `the field "return_link" is required`)
	}
	if len(link) > MaxReturnLinkBytes {
		return tooLong(field, MaxReturnLinkBytes)
	}
	for i := 0; i < len(link); i++ {
		if !uriByte(link[i]) {
			return fieldError(field, `the field "return_link" holds a character a link may not hold`)
		}
		if link[i] == '%' && (i+2 >= len(link) || !isHex(link[i+1]) || !isHex(link[i+2])) {
			return fieldError(field, `the field "return_link" holds a "%%" that starts no escape`)
		}
	}
	if !strings.HasPrefix(link, "https://") {
		return fieldError(field, `the field "return_link" must start with "https://"`)
	}
	rest := link[len("https://"):]
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	if strings.Contains(authority, "@") {
		return fieldError(field, `the field "return_link" may not hold a user name`)
	}
	host, port, ok := splitHostPort(authority)
	if ok && port != "" && portNumber(port) == 0 {
		ok = false
	}
	if ok {
		_, ok = checkHost(host)
	}
	if !ok {
		return fieldError(field, `the field "return_link" holds a host that is not a lower-case name or an address`)
	}
	return nil
}

func checkLanguage(lang string) error {
	if !slices.Contains(engine.Languages, lang) {
		return fieldError("language", `the field "language" is not one of the product's languages`)
	}
	return nil
}

func checkLimits(idle, life time.Duration) error {
	if idle < MinIdle || idle > MaxIdle {
		return fieldError("idle", `the field "idle" must be from %d to %d seconds`, int(MinIdle/time.Second), int(MaxIdle/time.Second))
	}
	// The floor of the life limit is the idle limit's (MinLife is MinIdle),
	// which the last check below holds.
	if life > MaxLife {
		return fieldError("life", `the field "life" must be from %d to %d seconds`, int(MinLife/time.Second), int(MaxLife/time.Second))
	}
	if life < idle {
		return fieldError("life", `the field "life" is shorter than the field "idle"`)
	}
	return nil
}

// checkName checks the connection's optional name by the rule the stand-alone
// way checks a saved connection's name by (the HTTP side's checkName): without
// its surrounding blanks it holds something and at most MaxNameChars
// characters. Empty, it is no name at all and passes; blanks alone are
// refused, as there. One check is added: the name must be UTF-8 text, since
// it does not always arrive as JSON, whose decoding would have made it so.
func checkName(name string) error {
	const field = "name"
	if name == "" {
		return nil
	}
	if !utf8.ValidString(name) {
		return fieldError(field, `the field "name" is not UTF-8 text`)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fieldError(field, `the field "name" holds only blanks`)
	}
	if utf8.RuneCountInString(name) > MaxNameChars {
		return &work.FieldError{Field: field, Message: fmt.Sprintf(`the field "name" is longer than %d characters`, MaxNameChars), Limit: MaxNameChars}
	}
	return nil
}

// checkDatabases checks the databases a registration lists: the only ones the
// sign-in may reach (engine.OpenOptions.Databases), at least one; where the
// driver's form names the database the connection is made to (its database
// field, engine.Field.Database), the list must hold it.
func checkDatabases(drivers *engine.Registry, driver string, values map[string]string, names []string) error {
	const field = "databases"
	if len(names) == 0 {
		return fieldError(field, `the field "databases" is required: the sign-in reaches only the databases it lists, at least one`)
	}
	if len(names) > MaxDatabases {
		return &work.FieldError{Field: field, Message: fmt.Sprintf(`the field "databases" holds more than %d names`, MaxDatabases), Limit: MaxDatabases}
	}
	for _, n := range names {
		if n == "" {
			return fieldError(field, `the field "databases" holds an empty name`)
		}
		if len(n) > MaxDatabaseBytes {
			return &work.FieldError{Field: field, Message: fmt.Sprintf(`a name in "databases" is longer than %d bytes`, MaxDatabaseBytes), Limit: MaxDatabaseBytes}
		}
		if !utf8.ValidString(n) || strings.IndexFunc(n, unicode.IsControl) >= 0 {
			return fieldError(field, `the field "databases" holds a name that is not text`)
		}
	}
	// checkConnection has passed: the driver is known.
	if d, ok := drivers.Driver(driver); ok {
		if home, has := engine.DatabaseOf(d.ConnectionForm(), values); has && home != "" && !slices.Contains(names, home) {
			return fieldError(field, `the field "databases" does not hold the database the connection is made to`)
		}
	}
	return nil
}

// checkConnection checks the connection's bounds, then its values and secrets
// against its driver's connection form, as the screens' form is checked
// (work.CheckConnection). No error repeats a value, a secret or a key that
// is not one of the form's.
func checkConnection(drivers *engine.Registry, driver string, values map[string]string, secrets map[string][]byte) error {
	if len(driver) > MaxDriverBytes {
		return tooLong("driver", MaxDriverBytes)
	}
	if len(values)+len(secrets) > MaxFields {
		return &work.FieldError{Field: "values", Message: fmt.Sprintf("the connection has more than %d fields", MaxFields), Limit: MaxFields}
	}
	for k, v := range values {
		if len(k) > MaxKeyBytes {
			return &work.FieldError{Field: "values", Message: fmt.Sprintf(`a key in "values" is longer than %d bytes`, MaxKeyBytes), Limit: MaxKeyBytes}
		}
		if len(v) > MaxValueBytes {
			return &work.FieldError{Field: "values", Message: fmt.Sprintf(`a field in "values" is longer than %d bytes`, MaxValueBytes), Limit: MaxValueBytes}
		}
		// A value that is not UTF-8 would be shown otherwise than it is used.
		if !utf8.ValidString(v) {
			return fieldError("values", `a field in "values" is not UTF-8 text`)
		}
	}
	sent := make(map[string]bool, len(secrets))
	for k, v := range secrets {
		if len(k) > MaxKeyBytes {
			return &work.FieldError{Field: "secrets", Message: fmt.Sprintf(`a key in "secrets" is longer than %d bytes`, MaxKeyBytes), Limit: MaxKeyBytes}
		}
		if len(v) > MaxSecretBytes {
			return &work.FieldError{Field: "secrets", Message: fmt.Sprintf(`a field in "secrets" is longer than %d bytes`, MaxSecretBytes), Limit: MaxSecretBytes}
		}
		sent[k] = len(v) > 0
	}
	_, err := work.CheckConnection(drivers, driver, values, sent, nil)
	return err
}
