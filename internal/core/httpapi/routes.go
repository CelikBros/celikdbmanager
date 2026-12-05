package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

// The limits the server sets. The screens cannot raise them.
const (
	// engineTimeout bounds a sign-in, a listing, a read and a count.
	engineTimeout = 30 * time.Second
	// pageSize is the read page size when none is asked for; maxPageSize
	// the largest that may be asked for.
	pageSize    = 100
	maxPageSize = 500
	// cellBytes is the longest value returned whole.
	cellBytes = 4096
	// answerBudget is the most a read page, a listing, a description or the
	// activity list may hold, counted as work's cost.go counts it (columns,
	// rows, names, comments, statements). A read page that would pass it
	// holds fewer rows than asked; a listing or the activity list fewer
	// entries, and says so; a description is refused.
	answerBudget = 16 << 20
	// nameLength is the longest connection name, in characters.
	nameLength = 200
)

// consoleLimits bound every statement a console runs.
var consoleLimits = engine.Limits{Timeout: 60 * time.Second, MaxRows: 1000, MaxCellBytes: cellBytes}

func (s *Server) routes() {
	const v1 = "/api/v1"

	// Signing in. These answer before setup and without a sign-in.
	s.handle("GET "+v1+"/state", public, s.state)
	s.handleAttempt("POST "+v1+"/setup", s.setUp)
	s.handleAttempt("POST "+v1+"/sign-in", s.signIn)
	s.handle("POST "+v1+"/sign-out", public, s.signOut)
	// The person is at the screen: the only request that extends the
	// sign-in (see access).
	s.handle("POST "+v1+"/presence", presence, s.presence)

	// Every route below needs a sign-in and none extends it. The screens
	// call the state, the activity list and the console status on their
	// own; they extend nothing like every other route.

	// What the program can do.
	s.handle("GET "+v1+"/drivers", signedIn, s.drivers)
	s.handle("GET "+v1+"/texts/{lang}", signedIn, s.texts)

	// Saved connections.
	s.handleLarge("GET "+v1+"/connections", s.listConnections)
	s.handle("POST "+v1+"/connections", signedIn, s.createConnection)
	s.handle("POST "+v1+"/connections/test", signedIn, s.testConnection)
	s.handle("GET "+v1+"/connections/{id}", signedIn, s.getConnection)
	s.handle("PUT "+v1+"/connections/{id}", signedIn, s.updateConnection)
	s.handle("DELETE "+v1+"/connections/{id}", signedIn, s.deleteConnection)

	// Work on a saved connection. Listing routes are POST so that paths and
	// names travel in the body, never in a URL or a log line.
	s.handle("POST "+v1+"/connections/{id}/open", signedIn, s.open)
	s.handle("POST "+v1+"/connections/{id}/close", signedIn, s.closeConnection)
	s.handleLarge("POST "+v1+"/connections/{id}/list", s.list)
	s.handleLarge("POST "+v1+"/connections/{id}/describe", s.describe)
	// An object's structure: the groups of a container, the sections of an
	// object, its facts, and one page of one section.
	s.handle("POST "+v1+"/connections/{id}/kinds", signedIn, s.kinds)
	s.handle("POST "+v1+"/connections/{id}/outline", signedIn, s.outline)
	s.handle("POST "+v1+"/connections/{id}/facts", signedIn, s.facts)
	s.handleLarge("POST "+v1+"/connections/{id}/section", s.section)
	s.handleLarge("POST "+v1+"/connections/{id}/read", s.read)
	s.handle("POST "+v1+"/connections/{id}/count", signedIn, s.count)
	s.handleLarge("GET "+v1+"/connections/{id}/activity", s.activity)
	s.handle("POST "+v1+"/connections/{id}/activity/stop", signedIn, s.stopActivity)

	// Consoles.
	s.handle("POST "+v1+"/connections/{id}/consoles", signedIn, s.newConsole)
	s.handle("GET "+v1+"/connections/{id}/consoles/{cid}", signedIn, s.consoleStatus)
	s.handle("DELETE "+v1+"/connections/{id}/consoles/{cid}", signedIn, s.closeConsole)
	s.handleLarge("POST "+v1+"/connections/{id}/consoles/{cid}/run", s.run)
	s.handle("POST "+v1+"/connections/{id}/consoles/{cid}/stop", signedIn, s.stopConsole)

	// Anything else under /api/ is unknown; everything outside it is the
	// screens.
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, coreError(codeNotFound, "there is no such route"))
	})
	s.mux.Handle("/", s.web)
}

// --- signing in -----------------------------------------------------------

type stateJSON struct {
	Product       string   `json:"product"`
	Version       string   `json:"version"`
	SetupRequired bool     `json:"setup_required"`
	SignedIn      bool     `json:"signed_in"`
	Languages     []string `json:"languages"`
	// IdleRemaining is how many seconds the sign-in lasts without a
	// request the person causes; 0 when not signed in.
	IdleRemaining int `json:"idle_remaining_seconds"`
	// SetupCodeRequired says, while setup is required, whether a setup made
	// by this request would need the setup code (see setupCodeNeeded); false
	// once the password is set.
	SetupCodeRequired bool `json:"setup_code_required"`
}

// state may be polled by the screens to show the remaining time; that never
// keeps the sign-in alive. It counts as signed in only with both the cookie
// and the page key.
func (s *Server) state(c *call) {
	out := stateJSON{
		Product:       product.Name,
		Version:       product.Version,
		SetupRequired: !s.auth.Store().IsSetUp(),
		Languages:     append([]string{}, engine.Languages...),
	}
	out.SetupCodeRequired = out.SetupRequired && s.setupCodeNeeded(c.r)
	if sess := s.session(c.r); sess != nil {
		out.SignedIn = true
		out.IdleRemaining = int(s.auth.Remaining(sess) / time.Second)
	}
	writeJSON(c.w, http.StatusOK, out)
}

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
func (s *Server) setUp(c *call) {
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
	if body.SetupCode == "" && !s.setupCodeNeeded(c.r) {
		creds, sess, err = s.auth.SetUpWithoutCode(body.Password)
	} else {
		creds, sess, err = s.auth.SetUp(body.SetupCode, body.Password)
	}
	if err != nil {
		fail(c.w, err)
		return
	}
	s.newWorkspace(sess)
	s.signedIn(c, creds)
	noContent(c.w)
}

func (s *Server) signIn(c *call) {
	var body passwordBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	creds, sess, err := s.auth.SignIn(body.Password)
	if err != nil {
		fail(c.w, err)
		return
	}
	s.newWorkspace(sess)
	s.signedIn(c, creds)
	noContent(c.w)
}

// signOut ends the sign-in: its engine sessions and consoles are closed and its
// data key dropped. Without a sign-in it does nothing and still succeeds.
func (s *Server) signOut(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if sess := s.session(c.r); sess != nil {
		s.auth.SignOut(sess)
	}
	s.clearCookie(c)
	noContent(c.w)
}

// presence restarts the idle limit. The page sends it when the person moves
// the pointer, types or touches, at most once a minute.
func (s *Server) presence(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	noContent(c.w)
}

// --- what the program can do ----------------------------------------------

func (s *Server) drivers(c *call) {
	out := []driverJSON{}
	for _, d := range s.reg.Drivers() {
		out = append(out, driverInfoJSON(d))
	}
	writeJSON(c.w, http.StatusOK, out)
}

// texts merges every driver's texts in one language into one object.
func (s *Server) texts(c *call) {
	lang := c.r.PathValue("lang")
	known := false
	for _, l := range engine.Languages {
		known = known || l == lang
	}
	if !known {
		writeError(c.w, http.StatusNotFound, coreError(codeNotFound, "there are no texts in that language"))
		return
	}
	out := map[string]string{}
	for _, d := range s.reg.Drivers() {
		for key, text := range d.Texts()[lang] {
			out[string(key)] = text
		}
	}
	writeJSON(c.w, http.StatusOK, out)
}

// --- saved connections ----------------------------------------------------

func (s *Server) listConnections(c *call) {
	out := []connectionJSON{}
	for _, conn := range s.auth.Store().Connections() {
		out = append(out, toConnectionJSON(conn))
	}
	writeJSON(c.w, http.StatusOK, out)
}

// getConnection answers one saved connection as the list gives it (an entry of
// listConnections: no secret, only which secrets are set), or not_found. It is
// not counted against maxAnswers, being one connection (see smallConnection),
// so a page can reload one connection while eight large answers are under way;
// a connection an older version stored past the bounds takes a place as a
// list does (see connectionPlace).
func (s *Server) getConnection(c *call) {
	conn, err := s.auth.Store().Connection(c.r.PathValue("id"))
	if err != nil {
		fail(c.w, err)
		return
	}
	out := toConnectionJSON(conn)
	release, ok := s.connectionPlace(c.w, &out)
	if !ok {
		return
	}
	defer release()
	writeJSON(c.w, http.StatusOK, out)
}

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

func (s *Server) createConnection(c *call) {
	var body connectionBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if err := checkName(body.Name); err != nil {
		fail(c.w, err)
		return
	}
	if _, err := work.CheckConnection(s.reg, body.Driver, body.Values, secretsSent(body.Secrets), nil); err != nil {
		fail(c.w, err)
		return
	}
	conn, err := c.sess.Create(standalone.Draft{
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
func (s *Server) updateConnection(c *call) {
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
	old, err := s.auth.Store().Connection(id)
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
	d, err := work.CheckConnection(s.reg, body.Driver, body.Values, secretsSent(body.Secrets), keep)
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
	conn, err := c.sess.Update(id, *body.Version, standalone.Draft{
		Name: strings.TrimSpace(body.Name), Driver: body.Driver, Values: body.Values, Secrets: wrapSecrets(body.Secrets),
	}, work.SecretKeys(d))
	if err != nil {
		fail(c.w, err)
		return
	}
	c.ws.CloseConnection(id)
	writeJSON(c.w, http.StatusOK, toConnectionJSON(conn))
}

func (s *Server) deleteConnection(c *call) {
	id := c.r.PathValue("id")
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if err := s.auth.Store().Delete(id); err != nil {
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
func (s *Server) testConnection(c *call) {
	var body testBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	d, err := work.CheckConnection(s.reg, body.Driver, body.Values, secretsSent(body.Secrets), nil)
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

// --- work on a saved connection -------------------------------------------

// engineCall starts a call on the engine session of the route's connection,
// signing in on first use (see work.Call). The call runs under call.Ctx, which
// ends with the request, after engineTimeout, when the person's sign-in ends
// and when the connection's open work is closed (an edit, a deletion, a close).
// The caller ends it with the returned function once it has read what the call
// returned.
func (s *Server) engineCall(c *call) (*work.Call, func(), bool) {
	return s.startCall(c, c.ws.Call)
}

// openCall is engineCall on a connection that is open already: it never signs
// in (see work.CallOpen).
func (s *Server) openCall(c *call) (*work.Call, func(), bool) {
	return s.startCall(c, c.ws.CallOpen)
}

// readCall is the call of a reading route (list, kinds, outline, facts,
// section, describe, read, count): engineCall, or, when the request says
// "open_only", openCall, which answers not_open instead of signing in on a
// connection that is not open. A screen that refreshes by itself asks so, as
// the activity list does, so that its refresh never signs in. The connection
// must exist either way: an unknown one is not_found, as with engineCall.
func (s *Server) readCall(c *call, openOnly bool) (*work.Call, func(), bool) {
	if !openOnly {
		return s.engineCall(c)
	}
	if _, err := s.auth.Store().Connection(c.r.PathValue("id")); err != nil {
		fail(c.w, err)
		return nil, nil, false
	}
	return s.openCall(c)
}

func (s *Server) startCall(c *call, start func(context.Context, string) (*work.Call, error)) (*work.Call, func(), bool) {
	ctx, cancel := context.WithTimeout(c.r.Context(), engineTimeout)
	ec, err := start(ctx, c.r.PathValue("id"))
	if err != nil {
		cancel()
		engineFail(c.w, err)
		return nil, nil, false
	}
	return ec, func() { ec.Done(); cancel() }, true
}

// callFail answers the error of an engine call. A call that was cut because
// the sign-in ended or the connection's open work was closed is answered with
// that (sign_in_required, not_open), whatever the driver returned.
func callFail(w http.ResponseWriter, ec *work.Call, err error) {
	if cut := ec.Interrupted(); cut != nil {
		fail(w, cut)
		return
	}
	engineFail(w, err)
}

// interrupted answers, and reports, a call that was cut because the sign-in
// ended or the connection's open work was closed, even though it returned
// without an error: what it read belongs to work that has ended, so it is
// never answered with 200.
func interrupted(w http.ResponseWriter, ec *work.Call) bool {
	if cut := ec.Interrupted(); cut != nil {
		fail(w, cut)
		return true
	}
	return false
}

type openJSON struct {
	Server   serverJSON    `json:"server"`
	Features []featureJSON `json:"features"`
	Levels   []levelJSON   `json:"levels"`
	// Connection is the saved connection as the open work was opened with
	// it (see newWorkspace).
	Connection *connectionJSON `json:"connection"`
}

func (s *Server) open(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.engineCall(c)
	if !ok {
		return
	}
	defer done()
	if interrupted(c.w, ec) {
		return
	}
	conn := connectionOf(ec.About)
	release, ok := s.connectionPlace(c.w, conn)
	if !ok {
		return
	}
	defer release()
	writeJSON(c.w, http.StatusOK, openJSON{
		Server:     toServerJSON(ec.Session.Server()),
		Features:   setJSON(ec.Session.Features()),
		Levels:     levelsJSON(ec.Driver),
		Connection: conn,
	})
}

func (s *Server) closeConnection(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	id := c.r.PathValue("id")
	if _, err := s.auth.Store().Connection(id); err != nil {
		fail(c.w, err)
		return
	}
	c.ws.CloseConnection(id)
	noContent(c.w)
}

// listBody asks for one page of a container: the entries whose names come
// after After (all of them when it is empty), in the order of their bytes
// (engine.NameLess).
//
// OpenOnly, here and in every reading route's body, asks for an answer only
// if the connection is open already (readCall).
type listBody struct {
	Path     []string `json:"path"`
	Kinds    []string `json:"kinds"`
	After    string   `json:"after"`
	OpenOnly bool     `json:"open_only"`
}

// objectBody names one object, for describe, outline and facts.
type objectBody struct {
	Path     []string `json:"path"`
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	OpenOnly bool     `json:"open_only"`
}

func (b objectBody) ref() engine.Ref {
	return refJSON{Path: b.Path, Kind: b.Kind, Name: b.Name}.ref()
}

// listJSON is one page of a listing, in the order of the entries' bytes. More
// says that the container holds more entries after the last one shown: the
// driver's page ended (engine.ListPage), or the answer would have passed its
// budget with the next one. The next page is asked for with that last entry's
// name as after.
type listJSON struct {
	Objects []objectJSON `json:"objects"`
	More    bool         `json:"more"`
}

func (s *Server) list(c *call) {
	var body listBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	kinds := make([]engine.Kind, 0, len(body.Kinds))
	for _, k := range body.Kinds {
		kinds = append(kinds, engine.Kind(k))
	}
	listing, err := ec.Session.List(ec.Ctx, engine.Path(body.Path), body.After, kinds...)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := listJSON{Objects: []objectJSON{}, More: listing.More}
	budget := answerBudget
	for _, o := range listing.Objects {
		if budget -= work.ObjectCost(o); budget < 0 {
			out.More = true
			break
		}
		out.Objects = append(out.Objects, objectJSON{Name: o.Ref.Name, Kind: string(o.Ref.Kind), Container: o.Container,
			Comment: o.Comment, CommentCut: o.CommentCut})
	}
	writeJSON(c.w, http.StatusOK, out)
}

// describeJSON is a relation's description. Caution is null, or the caution
// that holds a read or a count of the relation until the person acknowledges
// it (cautionJSON; engine.Relation.Caution).
type describeJSON struct {
	Columns []columnJSON `json:"columns"`
	Key     []string     `json:"key"`
	Comment string       `json:"comment"`
	Caution *cautionJSON `json:"caution"`
}

func (s *Server) describe(c *call) {
	var body objectBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	rel, err := ec.Session.Describe(ec.Ctx, body.ref())
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	key := rel.Key
	if key == nil {
		key = []string{}
	}
	caution := toCautionJSON(rel.Caution)
	cost := work.ColumnsCost(rel.Columns) + work.TextCost(rel.Comment)
	for _, k := range key {
		cost += work.TextCost(k)
	}
	if caution != nil {
		// At most 32 owners of 1 KiB each and a token: under 70 KiB.
		cost += work.TextCost(caution.Reason) + work.TextCost(caution.Token)
		for _, o := range caution.Owners {
			cost += work.TextCost(o)
		}
	}
	if cost > answerBudget {
		fail(c.w, &tooLargeError{"the description of this table or view passes 16 MiB, so it is not shown"})
		return
	}
	writeJSON(c.w, http.StatusOK, describeJSON{Columns: columnsJSON(rel.Columns), Key: key, Comment: rel.Comment, Caution: caution})
}

// kindsBody asks for the groups of one container.
type kindsBody struct {
	Path     []string `json:"path"`
	OpenOnly bool     `json:"open_only"`
}

// kindsJSON is the groups of a container, in the driver's order: every kind
// the engine has at that place, with how many objects of it there are (0
// included). At most engine.MaxKinds groups, each a kind and a number: under
// 4 KiB with the engines' kinds, so the answer is not counted against
// maxAnswers (see handleLarge).
type kindsJSON struct {
	Kinds []kindCountJSON `json:"kinds"`
	Cut   bool            `json:"cut"`
}

func (s *Server) kinds(c *call) {
	var body kindsBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	if !ec.Session.Features().Has(engine.StructureRead) {
		fail(c.w, notOffered(engine.StructureRead))
		return
	}
	kinds, err := ec.Session.Kinds(ec.Ctx, engine.Path(body.Path))
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := kindsJSON{Kinds: []kindCountJSON{}}
	for i, k := range kinds {
		if i == engine.MaxKinds {
			out.Cut = true
			break
		}
		out.Kinds = append(out.Kinds, kindCountJSON{Kind: string(k.Kind), Count: k.Count})
	}
	writeJSON(c.w, http.StatusOK, out)
}

// notOffered refuses a structure read the session does not offer.
func notOffered(id engine.Feature) error {
	return &engine.Error{Code: engine.CodeNotSupported, Message: "this connection does not offer " + string(id), Position: -1}
}

// outlineJSON is the sections an object has, in the driver's order. At most
// engine.MaxOutline parts, each a section's identifier and a number: under 4
// KiB with the drivers' identifiers, so the answer is not counted against
// maxAnswers.
//
// Cut, here and in the kinds and the facts, says that the driver handed out
// more than the contract allows and the rest was left out.
type outlineJSON struct {
	Parts []outlinePartJSON `json:"parts"`
	Cut   bool              `json:"cut"`
}

func (s *Server) outline(c *call) {
	var body objectBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	set := ec.Session.Features()
	if !set.Has(engine.StructureRead) {
		fail(c.w, notOffered(engine.StructureRead))
		return
	}
	outline, err := ec.Session.Outline(ec.Ctx, body.ref())
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := outlineJSON{Parts: []outlinePartJSON{}}
	for _, p := range outline.Parts {
		if len(out.Parts) == engine.MaxOutline {
			out.Cut = true
			break
		}
		// A part the session does not offer is never shown, whatever the
		// driver answered (engine.Session.Outline).
		if !set.Has(p.Section) {
			continue
		}
		out.Parts = append(out.Parts, outlinePartJSON{Section: string(p.Section), Count: p.Count})
	}
	writeJSON(c.w, http.StatusOK, out)
}

// factsJSON is what is known of an object as a whole. At most engine.MaxFacts
// facts whose keys and texts together are at most engine.FactsBytes (16 KiB):
// at most 64 × (112 + 80) bytes of overhead and 6 × 16 KiB of escaped text,
// about 110 KiB written, so the answer is not counted against maxAnswers.
type factsJSON struct {
	Facts []factJSON `json:"facts"`
	Cut   bool       `json:"cut"`
}

func (s *Server) facts(c *call) {
	var body objectBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	if !ec.Session.Features().Has(engine.StructureRead) {
		fail(c.w, notOffered(engine.StructureRead))
		return
	}
	facts, err := ec.Session.Facts(ec.Ctx, body.ref())
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := factsJSON{Facts: []factJSON{}}
	total := 0
	for i, f := range facts {
		// The contract's bounds, held here too: a fact past them is not
		// passed on.
		if total += len(f.Key) + len(f.Title) + len(f.Note) + engine.CellSize(f.Value); i == engine.MaxFacts || total > engine.FactsBytes {
			out.Cut = true
			break
		}
		out.Facts = append(out.Facts, factJSON{Key: f.Key, Kind: string(f.Kind), Title: string(f.Title),
			Value: toSectionCellJSON(f.Value), Heading: f.Heading, Note: f.Note})
	}
	writeJSON(c.w, http.StatusOK, out)
}

// sectionBody asks for one page of one section of an object: the rows after
// the row whose key is After (from the first when it is empty).
type sectionBody struct {
	Object   refJSON `json:"object"`
	Section  string  `json:"section"`
	After    string  `json:"after"`
	OpenOnly bool    `json:"open_only"`
}

// sectionJSON is one page of a section, in the order of the rows' keys. More
// says that rows follow the last one: the driver's page ended
// (engine.SectionPageRows, engine.SectionPageBytes), or the answer would have
// passed its budget with the next row. The next page is asked for with the
// last row's key as after.
type sectionJSON struct {
	Rows []sectionRowJSON `json:"rows"`
	More bool             `json:"more"`
}

func (s *Server) section(c *call) {
	var body sectionBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if body.Section == "" {
		fail(c.w, invalid(`the field "section" is required`))
		return
	}
	if len(body.After) > engine.MaxRowKey {
		fail(c.w, &work.FieldError{Field: "after", Message: `the field "after" is longer than ` + strconv.Itoa(engine.MaxRowKey) +
			` bytes, the longest key of a section's row`, Limit: engine.MaxRowKey})
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	id := engine.Feature(body.Section)
	if !ec.Session.Features().Has(id) {
		fail(c.w, notOffered(id))
		return
	}
	page, err := ec.Session.Section(ec.Ctx, body.Object.ref(), id, body.After)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := sectionJSON{Rows: []sectionRowJSON{}, More: page.More}
	budget := answerBudget
	for _, r := range page.Rows {
		if budget -= work.SectionRowCost(r); budget < 0 {
			out.More = true
			break
		}
		cells := make(map[string]sectionCellJSON, len(r.Cells))
		for k, v := range r.Cells {
			cells[k] = toSectionCellJSON(v)
		}
		out.Rows = append(out.Rows, sectionRowJSON{Key: r.Key, Cells: cells})
	}
	writeJSON(c.w, http.StatusOK, out)
}

// readRequestBody asks for one page of rows. Acknowledged is the token of the
// relation's caution the person has accepted (cautionJSON), or "" when they
// have accepted none: a read the caution holds is refused with caution
// (status 409) until the request carries its present token. The tool keeps no
// acknowledgement: every request that needs one carries it.
type readRequestBody struct {
	Relation     refJSON         `json:"relation"`
	Columns      []string        `json:"columns"`
	Filter       []conditionJSON `json:"filter"`
	Sort         []orderJSON     `json:"sort"`
	Offset       int64           `json:"offset"`
	PageSize     int             `json:"page_size"`
	Acknowledged string          `json:"acknowledged"`
	OpenOnly     bool            `json:"open_only"`
}

// checkAcknowledged refuses an acknowledgement longer than any token.
func checkAcknowledged(token string) error {
	if len(token) > engine.MaxCautionToken {
		return &work.FieldError{Field: "acknowledged", Message: `the field "acknowledged" is longer than ` +
			strconv.Itoa(engine.MaxCautionToken) + ` bytes, the longest token of a caution`, Limit: engine.MaxCautionToken}
	}
	return nil
}

// readJSON is one page of a read. More says that rows follow the page; the
// next page starts at NextOffset, which is the request's offset plus the number
// of rows in this page. SizeLimited says that the page holds fewer rows than
// asked because their data passed the page's byte budget (then More is true).
type readJSON struct {
	Columns     []columnJSON `json:"columns"`
	Rows        [][]cellJSON `json:"rows"`
	More        bool         `json:"more"`
	NextOffset  int64        `json:"next_offset"`
	SizeLimited bool         `json:"size_limited"`
}

func (s *Server) read(c *call) {
	var body readRequestBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	size := body.PageSize
	if size == 0 {
		size = pageSize
	}
	if size < 0 || size > maxPageSize {
		fail(c.w, invalid(`the field "page_size" must be between 1 and 500`))
		return
	}
	if body.Offset < 0 {
		fail(c.w, invalid(`the field "offset" must not be negative`))
		return
	}
	filter, err := conditions(body.Filter)
	if err != nil {
		fail(c.w, err)
		return
	}
	if err := checkAcknowledged(body.Acknowledged); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	rows, err := ec.Session.Read(ec.Ctx, engine.ReadRequest{
		Relation:     body.Relation.ref(),
		Columns:      body.Columns,
		Filter:       filter,
		Sort:         orders(body.Sort),
		Offset:       body.Offset,
		Acknowledged: body.Acknowledged,
		Limits:       engine.Limits{Timeout: engineTimeout, MaxRows: size, MaxCellBytes: cellBytes},
	})
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	defer rows.Close()
	cols := rows.Columns()
	budget, sizeLimited := answerBudget-work.ColumnsCost(cols), false
	if budget < 0 {
		fail(c.w, &tooLargeError{"the columns of this table or view alone pass 16 MiB, so no page of it can be shown"})
		return
	}
	var values [][]engine.Value
	for rows.Next(ec.Ctx) {
		row := rows.Row()
		cost := work.RowCost(row)
		if cost > budget {
			// The row is not returned: the caller reads it again from
			// next_offset.
			sizeLimited = true
			break
		}
		budget -= cost
		values = append(values, append([]engine.Value(nil), row...))
	}
	if err := rows.Err(); err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	writeJSON(c.w, http.StatusOK, readJSON{Columns: columnsJSON(cols), Rows: rowsJSON(values),
		More: sizeLimited || rows.More(), NextOffset: body.Offset + int64(len(values)), SizeLimited: sizeLimited})
}

// countBody asks for the number of rows; Acknowledged is as readRequestBody's.
type countBody struct {
	Relation     refJSON         `json:"relation"`
	Filter       []conditionJSON `json:"filter"`
	Estimate     bool            `json:"estimate"`
	Acknowledged string          `json:"acknowledged"`
	OpenOnly     bool            `json:"open_only"`
}

type countJSON struct {
	Rows      int64 `json:"rows"`
	Estimated bool  `json:"estimated"`
}

func (s *Server) count(c *call) {
	var body countBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	filter, err := conditions(body.Filter)
	if err != nil {
		fail(c.w, err)
		return
	}
	if err := checkAcknowledged(body.Acknowledged); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.readCall(c, body.OpenOnly)
	if !ok {
		return
	}
	defer done()
	n, err := ec.Session.Count(ec.Ctx, engine.CountRequest{
		Relation:     body.Relation.ref(),
		Filter:       filter,
		Estimate:     body.Estimate,
		Acknowledged: body.Acknowledged,
		Limits:       engine.Limits{Timeout: engineTimeout, MaxRows: 1, MaxCellBytes: cellBytes},
	})
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	writeJSON(c.w, http.StatusOK, countJSON{Rows: n.Rows, Estimated: n.Estimated})
}

// activityListJSON is the activity list, the longest running first. More says
// that more statements run than are shown: the driver's bound ended the list
// (engine.MaxActivity), or the answer would have passed its budget with the
// next one.
type activityListJSON struct {
	Activity []activityJSON `json:"activity"`
	More     bool           `json:"more"`
}

// activity is refreshed by the screen by itself; like every route it does
// not extend the sign-in. Being a GET, it never signs in to the database: on a
// connection that is not open it answers not_open, and the screen opens the
// connection with the route made for that.
func (s *Server) activity(c *call) {
	id := c.r.PathValue("id")
	if _, err := s.auth.Store().Connection(id); err != nil {
		fail(c.w, err)
		return
	}
	ec, done, ok := s.openCall(c)
	if !ok {
		return
	}
	defer done()
	list, err := ec.Session.Activity(ec.Ctx)
	if err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	out := activityListJSON{Activity: []activityJSON{}, More: list.More}
	budget := answerBudget
	for _, a := range list.Entries {
		if budget -= work.ActivityCost(a); budget < 0 {
			out.More = true
			break
		}
		out.Activity = append(out.Activity, activityJSON{ID: a.ID, User: a.User, Container: a.Container,
			Statement: a.Statement, StatementCut: a.StatementCut, Since: a.Since, Own: a.Own})
	}
	writeJSON(c.w, http.StatusOK, out)
}

type stopBody struct {
	ID string `json:"id"`
}

func (s *Server) stopActivity(c *call) {
	var body stopBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if body.ID == "" {
		fail(c.w, invalid(`the field "id" is required`))
		return
	}
	ec, done, ok := s.engineCall(c)
	if !ok {
		return
	}
	defer done()
	if err := ec.Session.Stop(ec.Ctx, body.ID); err != nil {
		callFail(c.w, ec, err)
		return
	}
	if interrupted(c.w, ec) {
		return
	}
	noContent(c.w)
}

// --- consoles -------------------------------------------------------------

type consoleBody struct {
	Path []string `json:"path"`
}

type newConsoleJSON struct {
	Console string `json:"console"`
}

func (s *Server) newConsole(c *call) {
	var body consoleBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), engineTimeout)
	defer cancel()
	id, err := c.ws.NewConsole(ctx, c.r.PathValue("id"), engine.Path(body.Path))
	if err != nil {
		engineFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusCreated, newConsoleJSON{Console: id})
}

func (s *Server) console(c *call) (*work.Console, bool) {
	k, err := c.ws.Console(c.r.PathValue("id"), c.r.PathValue("cid"))
	if err != nil {
		fail(c.w, err)
		return nil, false
	}
	return k, true
}

type consoleStatusJSON struct {
	Running       bool `json:"running"`
	InTransaction bool `json:"in_transaction"`
}

// consoleStatus is polled by the screen while a script runs.
func (s *Server) consoleStatus(c *call) {
	k, ok := s.console(c)
	if !ok {
		return
	}
	running, inTx := k.Status()
	writeJSON(c.w, http.StatusOK, consoleStatusJSON{Running: running, InTransaction: inTx})
}

func (s *Server) closeConsole(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if err := c.ws.CloseConsole(c.r.PathValue("id"), c.r.PathValue("cid")); err != nil {
		fail(c.w, err)
		return
	}
	noContent(c.w)
}

type runBody struct {
	Script       string `json:"script"`
	Confirmation string `json:"confirmation"`
}

// run runs a script. The run ends when the request ends, so a browser that
// goes away stops it too.
func (s *Server) run(c *call) {
	var body runBody
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	if strings.TrimSpace(body.Script) == "" {
		fail(c.w, work.ErrEmptyScript)
		return
	}
	k, ok := s.console(c)
	if !ok {
		return
	}
	result, err := k.Run(c.r.Context(), body.Script, body.Confirmation, consoleLimits)
	if err != nil {
		engineFail(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusOK, toRunJSON(result))
}

func (s *Server) stopConsole(c *call) {
	var body struct{}
	if err := decode(c.r, &body); err != nil {
		fail(c.w, err)
		return
	}
	k, ok := s.console(c)
	if !ok {
		return
	}
	k.Stop()
	noContent(c.w)
}
