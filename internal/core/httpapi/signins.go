package httpapi

import (
	"net/http"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/work"
)

// signins is who is signed in and what they may do: all that the server's
// request path asks of the way the program runs. The server, its checks and its
// shared routes reach a sign-in only through it; they never name how a sign-in
// was made, how a request names it, or where its connections are kept.
//
// The stand-alone way (standaloneMode, over package standalone) is the one the
// program runs today: one person, one sign-in at a time, named by a cookie and
// the page key, with the saved connections of the store. Another way plugs in
// by implementing these two interfaces and handing them to newServer (see
// New). What it may differ in:
//
//   - how a request names its sign-in (find): a cookie, a header, anything the
//     request carries;
//   - how many sign-ins are alive at once, each with its own workspace
//     (signin.workspace) and its own limits (find ends one past them, sweep
//     ends every one past them, remaining says how long one lasts);
//   - which connections a sign-in may use: its workspace's work.Source gives
//     the targets, and signin.connections and signin.connection what the
//     connection routes show and which identifiers they know;
//   - which host and origin a request must name (checkHost, origin);
//   - which routes exist beside the shared ones (routes): only the routes a
//     way registers exist in it; any other path under /api/ is answered as an
//     unknown route is.
//
// Ending a sign-in from outside a request (the program's stop, another
// program's word) is the way's own business: it closes the sign-in's workspace,
// and from then on find no longer answers the sign-in and its calls under way
// are cut (work.Workspace.Close).
type signins interface {
	// routes registers the routes only this way has (with Server.handle,
	// handleAttempt and handleLarge), under the API's prefix v1. The shared
	// routes are registered by the server itself (see Server.routes).
	routes(v1 string)
	// ready returns why every route that needs a sign-in is refused whatever
	// the request carries, or nil. The stand-alone way refuses with
	// standalone.ErrNotSetUp until the administrator password is set.
	ready() error
	// find returns the sign-in the request is made under, or nil (an untyped
	// nil) when it names none that is alive. It never counts as activity. A
	// sign-in it finds past its limits it ends, and answers nil.
	find(r *http.Request) signin
	// sweep ends every sign-in that is past its limits, and returns the
	// workspaces of those still alive, whose idle consoles the server then
	// closes. The program calls it now and then (see Server.Sweep).
	sweep() []*work.Workspace
	// setupState says, for the state answer, whether setup is still required
	// and whether a setup made by this request would need the setup code.
	setupState(r *http.Request) (required, codeRequired bool)
	// checkHost returns nil when the request's Host header names a host this
	// way answers for, or the refusal (a *hostError) otherwise. Every request
	// passes it first, before anything else is done with it.
	checkHost(r *http.Request) error
	// origin returns the one value the Origin header of a request that may
	// change something must carry (see Server.checkChange).
	origin(r *http.Request) string
}

// signin is one sign-in that is alive, as find returned it.
type signin interface {
	// workspace returns the sign-in's open work, or nil once it has ended.
	workspace() *work.Workspace
	// touch restarts the idle limit: the presence report (see access).
	touch()
	// remaining returns how long the sign-in lasts without another presence
	// report; 0 once it has ended.
	remaining() time.Duration
	// connections lists the connections the sign-in may use, as the API
	// writes them; never nil.
	connections() []connectionJSON
	// connection returns one of them, or the error that answers not_found
	// (work.ErrUnknownConnection, or the stand-alone store's own).
	connection(id string) (connectionJSON, error)
}

// What a way of running may add beside signins; the server asks for each by a
// type assertion, and a way without it does without.

// wayState is a way that adds something of its own to the state answer: what
// state returns, for the request's sign-in si (nil when it names none alive),
// is written under the key "panel"; nil leaves the key out.
type wayState interface {
	state(si signin) any
}

// wayEnd is a way that can end every sign-in at once: Server.EndSignins, which
// the program calls when it stops.
type wayEnd interface {
	endAll()
}
