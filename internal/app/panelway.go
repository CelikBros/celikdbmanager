package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/control"
	"github.com/CelikBros/celikdbmanager/internal/core/httpapi"
	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/drivers"
	"github.com/CelikBros/celikdbmanager/internal/product"
	"github.com/CelikBros/celikdbmanager/internal/webui"
)

// The panel way: the program runs inside the hosting panel, which signs people
// in. It has no data directory, no setup code, no saved connections and no TCP
// listener; nothing it holds outlives it. It listens on two Unix sockets:
//
//   - the HTTP socket, to which the panel's door forwards the person's
//     requests, adding the sign-in's binding (httpapi's panel way);
//   - the control socket, on which the panel registers and ends sign-ins
//     (package control).
//
// Each socket is handed over by the service manager (socket activation) or
// made by the program at a path it is given (see the system's own file). Every
// connection accepted on either is checked before a byte of it is read: the
// user id of the process at its other end must be the one allowed user id given
// at start, the panel's account. That check is the only authentication of the
// control socket. Where the peer's user id cannot be read, the program does not
// start in this way.
//
// What the panel's side was built against here (the sockets' names and the
// command line's flags) is kept in one place: in socketHTTP and socketControl,
// and in the command's main.go. A change to any of them is a change the panel
// must make too.

// The names of the two sockets, as the service manager hands them over
// (LISTEN_FDNAMES, the unit's FileDescriptorName=) and as the program names
// them in what it says.
const (
	socketHTTP    = "http"
	socketControl = "control"
)

// maxControlConnections bounds the connections open on the control socket at a
// time: only the panel's account reaches it, through a few connections.
const maxControlConnections = 16

// The control server's own time limits: a request's head and body arrive
// within controlReadTimeout; its answer is written within controlWriteTimeout,
// which leaves room for an end that waits for the ended sign-ins' work to close
// (the registry waits at most 15 seconds).
var (
	controlReadTimeout  = 10 * time.Second
	controlWriteTimeout = time.Minute
)

// panelSweepEvery is how often the panel way looks for idle sign-ins and
// consoles (sweepEvery; tests only make it shorter), and panelClock is the
// registry's clock (time.Now when nil; tests only set it).
var (
	panelSweepEvery = sweepEvery
	panelClock      func() time.Time
)

// controlMaxHeaderBytes bounds a control request's head: the panel sends a
// few short headers.
const controlMaxHeaderBytes = 16 << 10

// PanelConfig is what the panel way is started with.
type PanelConfig struct {
	// AllowedUser is the one account that may connect to either socket: a
	// user id in decimal, or a user name. Required.
	AllowedUser string
	// HTTPSocket and ControlSocket are the paths at which the program makes
	// its sockets. A socket the service manager hands over needs none, and
	// may not be given one too.
	HTTPSocket    string
	ControlSocket string
	// RequestLog receives the HTTP side's request log (see Config); nil
	// turns it off. The control API is never logged.
	RequestLog io.Writer
	// LargeAnswers is how many answers that may be large are made or written
	// at once: 1 or 2 (CheckLargeAnswers), and 2 when 0.
	LargeAnswers int
}

// PanelApp is the program running the panel way.
type PanelApp struct {
	allowed         uint32
	httpL, controlL net.Listener
	httpWhere       string
	controlWhere    string
	httpServer      *http.Server
	controlServer   *http.Server
	api             *httpapi.Server
	reg             *panel.Registry
	// procs and memoryLimit are the runtime's bounds the panel way set
	// (panelRuntime), for Announce; largeAnswers the bound on large answers
	// in force.
	procs        int
	memoryLimit  int64
	largeAnswers int
}

// panelSockets is what the system's own file opens: the two listening sockets
// as they are (before the peer check), where each is, the allowed user id, and
// how the user id of a connection's peer is read.
type panelSockets struct {
	http, control           net.Listener
	httpWhere, controlWhere string
	allowed                 uint32
	peerUID                 func(net.Conn) (uint32, error)
}

func (s *panelSockets) close() {
	if s.http != nil {
		_ = s.http.Close()
	}
	if s.control != nil {
		_ = s.control.Close()
	}
}

// errNoAllowedUser refuses the panel way without the allowed user.
func errNoAllowedUser() error {
	return fmt.Errorf("%s runs the panel way only for one allowed user, the panel's account, and none was given (-panel-user)", product.Name)
}

// NewPanel checks what the panel way needs, refuses to start where it does not
// hold (see the system's own file: openPanelSockets), and opens the sockets.
// It does not serve yet: see Serve.
func NewPanel(cfg PanelConfig) (*PanelApp, error) {
	if cfg.AllowedUser == "" {
		return nil, errNoAllowedUser()
	}
	if cfg.LargeAnswers != 0 {
		if err := CheckLargeAnswers(cfg.LargeAnswers); err != nil {
			return nil, err
		}
	}
	socks, err := openPanelSockets(cfg)
	if err != nil {
		return nil, err
	}
	a, err := newPanelApp(cfg, socks)
	if err != nil {
		socks.close()
		return nil, err
	}
	a.procs, a.memoryLimit = panelRuntime(os.Getenv)
	return a, nil
}

// newPanelApp wires the panel way over sockets already open.
func newPanelApp(cfg PanelConfig, socks *panelSockets) (*PanelApp, error) {
	drvs, err := drivers.Registry()
	if err != nil {
		return nil, fmt.Errorf("a driver breaks the rules of the contract: %w", err)
	}
	reg, err := panel.New(panel.Options{Drivers: drvs, Now: panelClock})
	if err != nil {
		return nil, err
	}
	large := cfg.LargeAnswers
	if large == 0 {
		large = panelAnswers
	}
	if err := CheckLargeAnswers(large); err != nil {
		return nil, err
	}
	ctl := control.New(reg)
	ctl.SetLargeAnswers(large)
	api := httpapi.New(httpapi.Options{
		Registry:   drvs,
		Panel:      reg,
		RequestLog: cfg.RequestLog,
		Web:        webui.FS(),
		WriteWait:  writeWait,
		MaxAnswers: large,
		AnswerWait: panelAnswerWait,
	})
	discard := log.New(io.Discard, "", 0)
	return &PanelApp{
		allowed:      socks.allowed,
		httpL:        &peerListener{Listener: socks.http, allowed: socks.allowed, peerUID: socks.peerUID, slots: make(connSlots, panelHTTPConnections)},
		controlL:     &peerListener{Listener: socks.control, allowed: socks.allowed, peerUID: socks.peerUID, slots: make(connSlots, maxControlConnections)},
		httpWhere:    socks.httpWhere,
		controlWhere: socks.controlWhere,
		api:          api,
		reg:          reg,
		largeAnswers: large,
		// The same server as the stand-alone way's (see New): no write or
		// read timeout of the server's own, the API bounds both itself.
		httpServer: &http.Server{
			Handler:           api,
			ReadHeaderTimeout: headerTimeout,
			IdleTimeout:       idleTimeout,
			MaxHeaderBytes:    panelMaxHeaderBytes,
			ErrorLog:          discard,
		},
		controlServer: &http.Server{
			Handler:           ctl,
			ReadHeaderTimeout: controlReadTimeout,
			ReadTimeout:       controlReadTimeout,
			WriteTimeout:      controlWriteTimeout,
			IdleTimeout:       idleTimeout,
			MaxHeaderBytes:    controlMaxHeaderBytes,
			// Nothing of the control API is written anywhere: the server's
			// own messages would quote what a request carried.
			ErrorLog: discard,
		},
	}, nil
}

// Announce writes where the program runs and who may reach it. Nothing secret.
func (a *PanelApp) Announce(w io.Writer) {
	fmt.Fprintf(w, "%s %s runs the panel way: the HTTP socket %s, the control socket %s; only user id %d may connect to them\n",
		product.Name, product.Version, a.httpWhere, a.controlWhere, a.allowed)
	limit := "none"
	if a.memoryLimit > 0 {
		limit = fmt.Sprintf("%d MiB", a.memoryLimit>>20)
	}
	fmt.Fprintf(w, "bounds: %d answers that may be large at once, %d connections to the HTTP socket, %d threads running Go code, collector's soft memory limit %s\n",
		a.largeAnswers, panelHTTPConnections, a.procs, limit)
}

// Serve answers on both sockets until ctx ends or one of them fails, then
// stops: it stops accepting on both, ends every sign-in (which closes their
// engine sessions and consoles and wipes their passwords), lets the requests
// under way finish (at most 10 seconds), ends any sign-in a registration under
// way added meanwhile, and closes the sockets it made, which removes their
// files. The sweep of idle sign-ins and consoles runs as in the stand-alone
// way.
func (a *PanelApp) Serve(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(panelSweepEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				a.api.Sweep()
			}
		}
	}()
	errc := make(chan error, 2)
	go func() { errc <- a.httpServer.Serve(a.httpL) }()
	go func() { errc <- a.controlServer.Serve(a.controlL) }()

	var err error
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	close(done)
	a.stop()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func (a *PanelApp) stop() {
	_ = a.httpL.Close()
	_ = a.controlL.Close()
	a.api.EndSignins()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, s := range []*http.Server{a.httpServer, a.controlServer} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.Shutdown(shutdown)
		}()
	}
	wg.Wait()
	a.api.EndSignins()
	a.api.Close()
}

// peerListener accepts a connection only from the allowed user id, and only
// while a slot is free. A connection whose peer is another user, or whose
// peer's user id cannot be read, is closed before anything of it is read or
// written, and the next is waited for: nothing weaker stands in for the check.
type peerListener struct {
	net.Listener
	allowed uint32
	peerUID func(net.Conn) (uint32, error)
	slots   connSlots
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uid, err := l.peerUID(c)
		if err != nil || uid != l.allowed {
			_ = c.Close()
			continue
		}
		select {
		case l.slots <- struct{}{}:
			return &slotConn{Conn: c, slots: l.slots}, nil
		default:
			_ = c.Close()
		}
	}
}
