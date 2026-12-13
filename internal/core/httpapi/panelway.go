package httpapi

import (
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// panelMode is the way of running inside the hosting panel (see signins): the
// panel signs people in and registers each sign-in in the registry (package
// panel) over a control connection of its own; the panel's door, in front of
// the program, re-admits every request and adds the sign-in's binding to it in
// the header BindingHeader, having taken away any such header the browser
// sent. Many sign-ins are alive at once, each with one connection, its own
// origin, its own limits and its own workspace, made when the sign-in is first
// used. No cookie, no program password, no setup, no saved connections: the
// stand-alone way's routes do not exist here.
//
// What the panel's side was built against (the header's name and the form of
// its value, what the state answer adds) is kept in this file, in
// BindingHeader, bindingChars, bindingOf and panelState. A change to any of
// them is a change the panel must make too.
type panelMode struct {
	s   *Server
	reg *panel.Registry
}

// panelSignin is a live sign-in of the registry, as find found it.
type panelSignin struct {
	m  *panelMode
	si *panel.Signin
}

// BindingHeader is the request header that names a request's sign-in: the
// sign-in's binding, the 32 bytes the panel made, in base64url without padding
// (RFC 4648, section 5), 43 characters. A request names a sign-in only when it
// carries exactly one such header with exactly such a value.
const BindingHeader = "X-CDM-Binding"

// bindingChars is the length of a binding written as the header carries it.
var bindingChars = base64.RawURLEncoding.EncodedLen(panel.BindingSize)

// bindingOf decodes the request's binding into dst, and reports whether the
// request carries one: exactly one BindingHeader, of exactly bindingChars
// characters of base64url and nothing else, whose last character carries no
// bits beyond the binding's, so that each binding has one spelling only.
//
// What does it: the length; the decoder of base64url without padding, which
// refuses padding, a blank and any character of the other alphabet; its strict
// mode, which refuses a last character with bits set beyond the binding's
// (RFC 4648, section 3.5); and the count of bytes decoded, which must be the
// binding's whole size, since the decoder passes over a line break (Go's
// encoding/base64, Encoding.Strict) and so decodes fewer bytes from a value
// that holds one. The caller clears dst.
func bindingOf(r *http.Request, dst *[panel.BindingSize]byte) bool {
	values := r.Header.Values(BindingHeader)
	if len(values) != 1 || len(values[0]) != bindingChars {
		return false
	}
	n, err := base64.RawURLEncoding.Strict().Decode(dst[:], []byte(values[0]))
	return err == nil && n == panel.BindingSize
}

// lookup returns the live sign-in the request names, or nil. Like the
// registry's Lookup it never counts as activity, and ends a sign-in it finds
// past its limits. The decoded binding is cleared before it returns.
func (m *panelMode) lookup(r *http.Request) *panel.Signin {
	var binding [panel.BindingSize]byte
	defer clear(binding[:])
	if !bindingOf(r, &binding) {
		return nil
	}
	return m.reg.Lookup(binding[:])
}

// The stand-alone way's routes (setup, sign-in, sign-out, saving, editing,
// removing and testing connections) do not exist in this way: a request to one
// is answered as a request to any unknown route is.
func (m *panelMode) routes(string) {}

func (m *panelMode) ready() error { return nil }

// find returns the sign-in the request names, with its workspace, made on the
// sign-in's first use and attached to it once: two requests that make one at
// the same time end with the same one (panel.Signin.Attach closes the other).
// A sign-in that ended in between is nobody.
func (m *panelMode) find(r *http.Request) signin {
	si := m.lookup(r)
	if si == nil {
		return nil
	}
	return m.withWorkspace(si)
}

// withWorkspace returns si as find answers it, with its workspace made and
// attached if it had none, or nil once si has ended.
func (m *panelMode) withWorkspace(si *panel.Signin) signin {
	if _, ok := si.Attached().(*work.Workspace); !ok {
		if si.Attach(m.newWorkspace(si)) == nil {
			return nil
		}
	}
	return &panelSignin{m: m, si: si}
}

// newWorkspace makes a sign-in's workspace over its one connection. What it
// keeps with the open work, beside its session, is the connection as the API
// writes it (see connectionJSON), which never changes in the sign-in's life.
func (m *panelMode) newWorkspace(si *panel.Signin) *work.Workspace {
	return m.s.newWork(func(id string) (engine.Target, engine.Secrets, any, error) {
		target, secrets, err := si.Resolve(id)
		if err != nil {
			return engine.Target{}, nil, nil, err
		}
		return target, secrets, m.connectionOf(si), nil
	}, openOptions(si))
}

// sweep ends every sign-in past its limits and returns the workspaces of
// those still alive that have one.
func (m *panelMode) sweep() []*work.Workspace {
	var out []*work.Workspace
	for _, si := range m.reg.Sweep() {
		if ws, ok := si.Attached().(*work.Workspace); ok {
			out = append(out, ws)
		}
	}
	return out
}

// endAll ends every sign-in (see Server.EndSignins).
func (m *panelMode) endAll() { m.reg.EndAll() }

// setupState: nothing is ever set up in this way.
func (m *panelMode) setupState(*http.Request) (required, codeRequired bool) { return false, false }

// checkHost holds a request that names a live sign-in to its sign-in's origin:
// the Host header must be exactly the host and port of the origin, as a
// browser writes them for it (the origin is checked at registration to be
// written as a browser writes it: lower case, no default port). A request that
// names no live sign-in passes here, whatever its host, and is then refused
// for want of a sign-in on every route that needs one; what it is told never
// depends on whether a binding it carries was ever alive.
func (m *panelMode) checkHost(r *http.Request) error {
	si := m.lookup(r)
	if si == nil {
		return nil
	}
	origin := si.Origin()
	_, hostport, _ := strings.Cut(origin, "://")
	if r.Host != hostport {
		return &hostError{"this sign-in answers only at " + origin + "; open the tool from the panel again"}
	}
	return nil
}

// origin is the origin of the sign-in the request names. For a request that
// names no live sign-in it is the request's own Origin header, so that
// checkChange passes it and the route refuses it for want of a sign-in
// (sign_in_required, or not_found for a route that does not exist), as it does
// a request without a body: no route of this way changes anything without a
// sign-in, and the answer stays the same whether a binding the request carries
// was ever alive or not.
func (m *panelMode) origin(r *http.Request) string {
	if si := m.lookup(r); si != nil {
		return si.Origin()
	}
	return r.Header.Get("Origin")
}

// panelState is what the state answer adds in this way, under the key
// "panel": to a request that names a live sign-in, the link back to the panel,
// the sign-in's language, the databases the sign-in may reach and the most
// connections to the database server the sign-in holds at once (1 or 2: the
// screens can say, before anything is refused, that an open console holds
// one of them); to any other, an empty object, so that the screens know the
// way they run in and show "open the tool from the panel again" rather than a
// sign-in form.
type panelState struct {
	ReturnLink  string   `json:"return_link"`
	Language    string   `json:"language"`
	Databases   []string `json:"databases"`
	Connections int      `json:"connections"`
}

func (m *panelMode) state(si signin) any {
	ps, ok := si.(*panelSignin)
	if !ok {
		return struct{}{}
	}
	return panelState{ReturnLink: ps.si.ReturnLink(), Language: ps.si.Language(), Databases: ps.si.Databases(),
		Connections: ps.si.Connections()}
}

// connectionOf is the sign-in's one connection as the API writes it. Its name
// is the one the registration gave, or, when it gave none, the driver's
// display name. Its version is always 1: the connection never changes in the
// sign-in's life, and no route of this way edits it.
func (m *panelMode) connectionOf(si *panel.Signin) connectionJSON {
	c := si.Connection()
	name := c.Name
	if name == "" {
		if d, ok := m.s.reg.Driver(c.Driver); ok {
			name = d.Info().Name
		}
	}
	return connectionJSON{ID: c.ID, Name: name, Version: 1, Driver: c.Driver, Values: c.Values, SecretsSet: c.SecretsSet}
}

func (ps *panelSignin) workspace() *work.Workspace {
	ws, _ := ps.si.Attached().(*work.Workspace)
	return ws
}

func (ps *panelSignin) touch() { ps.si.Touch() }

func (ps *panelSignin) remaining() time.Duration { return ps.si.Remaining() }

// connections lists the sign-in's one connection.
func (ps *panelSignin) connections() []connectionJSON {
	return []connectionJSON{ps.m.connectionOf(ps.si)}
}

func (ps *panelSignin) connection(id string) (connectionJSON, error) {
	c := ps.m.connectionOf(ps.si)
	if id != c.ID {
		return connectionJSON{}, work.ErrUnknownConnection
	}
	return c, nil
}
