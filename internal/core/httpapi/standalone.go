package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// standaloneMode is the stand-alone way of running (see signins): one person
// sets the administrator password, signs in with it, and works on the saved
// connections of the store, which are sealed with a key that password opens.
// One sign-in is current at a time (standalone.Auth); a request names it with
// the cookie standalone.SessionCookie and the page key header together. The
// program answers on the loopback addresses at its port (Options.Port and
// Hosts), and the setup rule of setup.go decides when setup needs the code.
type standaloneMode struct {
	s    *Server
	auth *standalone.Auth
}

// standaloneSignin is the current stand-alone sign-in, as find found it.
type standaloneSignin struct {
	auth *standalone.Auth
	sess *standalone.Session
}

// routes registers what only the stand-alone way has: setup, sign-in and
// sign-out, and saving, editing, removing and testing connections.
func (m *standaloneMode) routes(v1 string) {
	s := m.s
	s.handleAttempt("POST "+v1+"/setup", m.setUp)
	s.handleAttempt("POST "+v1+"/sign-in", m.signIn)
	s.handle("POST "+v1+"/sign-out", public, m.signOut)

	s.handle("POST "+v1+"/connections", signedIn, m.createConnection)
	s.handle("POST "+v1+"/connections/test", signedIn, m.testConnection)
	s.handle("PUT "+v1+"/connections/{id}", signedIn, m.updateConnection)
	s.handle("DELETE "+v1+"/connections/{id}", signedIn, m.deleteConnection)
}

func (m *standaloneMode) ready() error {
	if !m.auth.Store().IsSetUp() {
		return standalone.ErrNotSetUp
	}
	return nil
}

func (m *standaloneMode) find(r *http.Request) signin {
	sess := m.session(r)
	if sess == nil {
		return nil
	}
	return &standaloneSignin{auth: m.auth, sess: sess}
}

// sweep ends the sign-in if it has been idle past its limit, and returns the
// workspace of the one still current, if any.
func (m *standaloneMode) sweep() []*work.Workspace {
	m.auth.Sweep()
	if cur := m.auth.Current(); cur != nil {
		if ws, ok := cur.Attached().(*work.Workspace); ok {
			return []*work.Workspace{ws}
		}
	}
	return nil
}

// endAll ends the current sign-in, if any (see Server.EndSignins).
func (m *standaloneMode) endAll() { m.auth.EndAll() }

func (m *standaloneMode) setupState(r *http.Request) (required, codeRequired bool) {
	required = !m.auth.Store().IsSetUp()
	return required, required && m.s.setupCodeNeeded(r)
}

func (m *standaloneMode) checkHost(r *http.Request) error {
	if m.s.allowedHost(r) {
		return nil
	}
	return m.s.wrongHost()
}

// origin is this program's own scheme and the host the request names, which
// checkHost has found to be one of the program's own.
func (m *standaloneMode) origin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (si *standaloneSignin) workspace() *work.Workspace {
	ws, _ := si.sess.Attached().(*work.Workspace)
	return ws
}

func (si *standaloneSignin) touch() { si.auth.Touch(si.sess) }

func (si *standaloneSignin) remaining() time.Duration { return si.auth.Remaining(si.sess) }

// connections lists every saved connection: the stand-alone sign-in may use
// them all.
func (si *standaloneSignin) connections() []connectionJSON {
	out := []connectionJSON{}
	for _, conn := range si.auth.Store().Connections() {
		out = append(out, toConnectionJSON(conn))
	}
	return out
}

func (si *standaloneSignin) connection(id string) (connectionJSON, error) {
	conn, err := si.auth.Store().Connection(id)
	if err != nil {
		return connectionJSON{}, err
	}
	return toConnectionJSON(conn), nil
}

// sessionOf returns the stand-alone session a call is made under. Only the
// routes this way registers call it, so every call they see was found by its
// find.
func sessionOf(c *call) *standalone.Session {
	return c.sess.(*standaloneSignin).sess
}

// PageKeyHeader is the request header that carries the second value of a
// sign-in (see standalone.Credentials). The answers to setup and sign-in carry
// it under the same name; the page keeps it in its own storage and sends it
// with every request.
const PageKeyHeader = "X-CDM-Key"

// session returns the signed-in session the request's cookie and page key
// belong to, or nil. It does not count as activity.
//
// A browser sends every cookie of the name that applies to the request: the
// program's own, and any that a page on another port of the same host name set
// (cookies do not keep ports apart, RFC 6265bis, section 8.5), with another
// path or before the program's own was set. Every one of them is looked at,
// never one chosen by its position, and the program sets no cap of its own on
// how many: a cap would let another port keep the person out by setting that
// many. The request is signed in when one of them names the live sign-in and
// the page key header names the same sign-in (both compared in constant time,
// see standalone.Auth.LookupAny). A cookie that names no sign-in is passed
// over, not refused.
//
// The bounds are the program's head limit (1 MiB, app's maxHeaderBytes, set
// above the most cookie bytes a browser sends to one host, so that foreign
// cookies cannot get every request refused with 431) and Go's own: Go's server
// parses at most 3,000 cookies of a request and gives none at all for a request
// with more (net/http, cookie.go, defaultCookieMaxNum, as of Go 1.27.1). A
// browser keeps at most 180 cookies for a host (180 more partitioned in
// Chromium), so no browser meets Go's bound. Each cookie looked at costs one
// base64 decoding and one SHA-256 of 32 bytes, with no key derivation and
// nothing allocated beyond Go's own cookie parsing, so 3,000 of them are cheap
// (TestAHeadFullOfForeignCookiesIsCheap measures it, well under a millisecond).
//
// What remains: a page on another port of the same host name, while it is
// open in the person's browser, can overwrite or delete the program's cookie
// (same name, path and host), or crowd it out of the browser's store (a
// browser that holds its most for the host drops cookies to make room, and
// Safari leaves cookies out of a Cookie header past a size of its own), and do
// it again each time the person signs in. That signs the person out, as often
// as the page likes, and lets nobody in. The page also receives the cookie's
// value, which is of no use without the page key, kept by the browser for this
// program's own origin only.
func (m *standaloneMode) session(r *http.Request) *standalone.Session {
	cookies := r.CookiesNamed(standalone.SessionCookie)
	if len(cookies) == 0 {
		return nil
	}
	keys := r.Header.Values(PageKeyHeader)
	if len(keys) != 1 {
		return nil
	}
	return m.auth.LookupAny(func(yield func(string) bool) {
		for _, c := range cookies {
			if !yield(c.Value) {
				return
			}
		}
	}, keys[0])
}

// signedIn hands a new sign-in's two values to the browser.
func (m *standaloneMode) signedIn(c *call, creds standalone.Credentials) {
	c.w.Header().Set(PageKeyHeader, creds.PageKey)
	m.setCookie(c, creds.Cookie)
}

func (m *standaloneMode) setCookie(c *call, token string) {
	// RFC 6265bis: HttpOnly keeps the token from scripts, SameSite=Strict
	// keeps the browser from sending it with a request another site starts.
	// Secure is set when the request came over TLS; on a plain loopback
	// connection a Secure cookie would not be sent back at all.
	http.SetCookie(c.w, &http.Cookie{
		Name:     standalone.SessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   c.r.TLS != nil,
	})
}

func (m *standaloneMode) clearCookie(c *call) {
	http.SetCookie(c.w, &http.Cookie{
		Name:     standalone.SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   c.r.TLS != nil,
	})
}

// newWorkspace gives a new sign-in its own workspace, which ends with it.
//
// What the workspace keeps with each open work, beside its session, is the
// saved connection as it was read for the sign-in (a connectionJSON: no
// secret, only which secrets are set), from the same reading of the store as
// the target. The open answer and every confirmation answer show that, not a
// new reading of the store: what they show is what the work was opened with.
// What binds a console to it: an edit of the connection closes the
// connection's open work and its consoles (see updateConnection), a console
// is reached only through its random identifier, never made again, and a
// confirmation token is signed for that console alone (see work.Console). So
// a console made before an edit can run nothing after it, and a confirmation
// given for it is worth nothing on a console made after.
func (m *standaloneMode) newWorkspace(sess *standalone.Session) {
	source := func(id string) (engine.Target, engine.Secrets, any, error) {
		conn, target, secrets, err := sess.ResolveConnection(id)
		if errors.Is(err, standalone.ErrUnknown) {
			err = work.ErrUnknownConnection
		}
		if err != nil {
			return engine.Target{}, nil, nil, err
		}
		return target, secrets, toConnectionJSON(conn), nil
	}
	sess.Attach(m.s.newWork(source, engine.OpenOptions{}))
}

// --- signing in -----------------------------------------------------------

type passwordBody struct {
	Password string `json:"password"`
}

// setupBody is what setup takes: the one-time setup code the program made
// at start, and the administrator password. A plainly local request may leave
// the code out or empty (see setupCodeNeeded).
type setupBody struct {
	SetupCode string `json:"setup_code"`
	Password  string `json:"password"`
}

// setUp sets the administrator password. A code that is sent is always
// checked, on a plainly local request too: a wrong one is refused, never
// passed over, so that what a request says is never taken for something else.
func (m *standaloneMode) setUp(c *call) {
	var body setupBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	var (
		creds standalone.Credentials
		sess  *standalone.Session
		err   error
	)
	if body.SetupCode == "" && !m.s.setupCodeNeeded(c.r) {
		creds, sess, err = m.auth.SetUpWithoutCode(body.Password)
	} else {
		creds, sess, err = m.auth.SetUp(body.SetupCode, body.Password)
	}
	if err != nil {
		fail(c.w, err)
		return
	}
	m.newWorkspace(sess)
	m.signedIn(c, creds)
	noContent(c.w)
}

func (m *standaloneMode) signIn(c *call) {
	var body passwordBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	creds, sess, err := m.auth.SignIn(body.Password)
	if err != nil {
		fail(c.w, err)
		return
	}
	m.newWorkspace(sess)
	m.signedIn(c, creds)
	noContent(c.w)
}

// signOut ends the sign-in: its engine sessions and consoles are closed and its
// data key dropped. Without a sign-in it does nothing and still succeeds.
func (m *standaloneMode) signOut(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if sess := m.session(c.r); sess != nil {
		m.auth.SignOut(sess)
	}
	m.clearCookie(c)
	noContent(c.w)
}

// --- saved connections ----------------------------------------------------

func checkName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return &work.FieldError{Field: "name", Message: `the field "name" is required`}
	}
	if utf8.RuneCountInString(name) > nameLength {
		return &work.FieldError{Field: "name", Message: `the field "name" is longer than 200 characters`, Limit: nameLength}
	}
	return nil
}

// secretsSent says, for the form check, which secrets a request carries and
// whether each holds a value ("" holds none); the values stay here.
func secretsSent(secrets map[string]string) map[string]bool {
	sent := make(map[string]bool, len(secrets))
	for k, v := range secrets {
		sent[k] = v != ""
	}
	return sent
}

func (m *standaloneMode) createConnection(c *call) {
	var body connectionBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if err := checkName(body.Name); err != nil {
		fail(c.w, err)
		return
	}
	if _, err := work.CheckConnection(m.s.reg, body.Driver, body.Values, secretsSent(body.Secrets), nil); err != nil {
		fail(c.w, err)
		return
	}
	conn, err := sessionOf(c).Create(standalone.Draft{
		Name: strings.TrimSpace(body.Name), Driver: body.Driver, Values: body.Values, Secrets: wrapSecrets(body.Secrets),
	})
	if err != nil {
		fail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusCreated, toConnectionJSON(conn))
}

// secretRequired refuses an edit that changes a connection's driver or values
// without carrying again a secret stored for it: the stored secret is not
// kept for other settings, so that it can never be sent to another host.
// required says that the form marks the field required, so that "" would not
// clear it but be refused (work.CheckConnection).
type secretRequired struct {
	field    string
	required bool
}

func (e *secretRequired) Error() string { return "a stored secret must be sent again" }

// updateConnection replaces a connection. While the driver and the values stay
// as stored (a new name alone), a secret key that is absent keeps the stored
// secret. When the driver or any value changes, no stored secret is kept: the
// request must carry each one again, or "" to clear it, and is otherwise
// refused with secret_required, changing nothing. Present with "" a secret is
// cleared, unless the form requires it: a required secret that the form shows
// may be neither cleared nor missing (invalid_request, `the field "password"
// is required`), so a connection stored without one (by an older version)
// cannot be edited, not even renamed, until it is typed. The connection's open
// engine session, if any, is closed: it was opened with the old settings.
//
// The request names the version of the connection the edit was made from; when
// the stored connection has another version, it was changed since (in another
// window), and the edit is refused with edited_elsewhere, changing nothing.
func (m *standaloneMode) updateConnection(c *call) {
	id := c.r.PathValue("id")
	var body updateBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if body.Version == nil {
		fail(c.w, invalid(`the field "version" is required: the version of the connection the edit was made from`))
		return
	}
	old, err := m.auth.Store().Connection(id)
	if err != nil {
		fail(c.w, err)
		return
	}
	// Store.Update checks the version again under the store's lock, which is
	// what keeps two edits apart; this check only tells the person before the
	// form's own errors that the edit is stale.
	if old.Version != *body.Version {
		fail(c.w, standalone.ErrEditedElsewhere)
		return
	}
	if err := checkName(body.Name); err != nil {
		fail(c.w, err)
		return
	}
	stored := make(map[string]bool)
	for _, k := range old.SecretsSet {
		stored[k] = true
	}
	keep := func(key string) bool {
		_, given := body.Secrets[key]
		return stored[key] && !given
	}
	d, err := work.CheckConnection(m.s.reg, body.Driver, body.Values, secretsSent(body.Secrets), keep)
	if err != nil {
		fail(c.w, err)
		return
	}
	if !old.SameSettings(body.Driver, body.Values) {
		secretKeys := work.SecretKeys(d)
		required := make(map[string]bool)
		for _, f := range d.ConnectionForm() {
			required[f.Key] = f.Required
		}
		for _, k := range old.SecretsSet {
			if _, given := body.Secrets[k]; !given && secretKeys[k] {
				fail(c.w, &secretRequired{field: k, required: required[k]})
				return
			}
		}
	}
	conn, err := sessionOf(c).Update(id, *body.Version, standalone.Draft{
		Name: strings.TrimSpace(body.Name), Driver: body.Driver, Values: body.Values, Secrets: wrapSecrets(body.Secrets),
	}, work.SecretKeys(d))
	if err != nil {
		fail(c.w, err)
		return
	}
	c.ws.CloseConnection(id)
	writeJSON(c.w, http.StatusOK, toConnectionJSON(conn))
}

func (m *standaloneMode) deleteConnection(c *call) {
	id := c.r.PathValue("id")
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if err := m.auth.Store().Delete(id); err != nil {
		fail(c.w, err)
		return
	}
	c.ws.CloseConnection(id)
	noContent(c.w)
}

type testJSON struct {
	Server serverJSON `json:"server"`
}

// testConnection signs in to the database with what the form holds, says what
// answered, and signs out. Nothing is saved. At most work.MaxTests tests are
// under way at once in a sign-in; one more is refused at once with
// too_many_tests.
func (m *standaloneMode) testConnection(c *call) {
	var body testBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	d, err := work.CheckConnection(m.s.reg, body.Driver, body.Values, secretsSent(body.Secrets), nil)
	if err != nil {
		fail(c.w, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), engineTimeout)
	defer cancel()
	server, err := c.ws.Test(ctx, d, engine.Target{Driver: body.Driver, Values: body.Values}, wrapSecrets(body.Secrets))
	if err != nil {
		engineFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusOK, testJSON{Server: toServerJSON(server)})
}
