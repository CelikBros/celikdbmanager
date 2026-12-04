// Package app is the composition root: it builds the registry of drivers,
// opens the store, wires the core together and runs the HTTP server. It is the
// one place besides internal/drivers that may know which engines exist.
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
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/httpapi"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/drivers"
	"github.com/CelikBros/celikdbmanager/internal/product"
	"github.com/CelikBros/celikdbmanager/internal/webui"
)

// DefaultListen is the address the program listens on unless told otherwise:
// port 8480 on both loopback addresses (see listen.go).
const DefaultListen = "localhost:8480"

// The server's own time limits for a connection. tests shorten them.
var (
	// headerTimeout bounds the time for reading a request's head.
	headerTimeout = 10 * time.Second
	// idleTimeout bounds how long a kept-alive connection waits for its
	// next request.
	idleTimeout = 30 * time.Second
)

// maxHeaderBytes bounds a request's head.
const maxHeaderBytes = 64 << 10

// sweepEvery is how often idle sign-ins and consoles are looked for.
const sweepEvery = 15 * time.Second

// Config is what the program is started with.
type Config struct {
	// Listen is host:port, DefaultListen when empty. The host part is
	// "localhost", which holds the port on both loopback addresses (127.0.0.1
	// and ::1, or 127.0.0.1 alone on a machine without IPv6), or one literal
	// loopback address (127.0.0.1 or ::1), which holds exactly that one.
	// "localhost" is never resolved by name. Port 0 takes a free port.
	Listen string
	// Data is the data directory; DefaultDataDir when empty.
	Data string
	// Log receives the request log; os.Stderr when nil.
	Log io.Writer
	// KDF overrides the key derivation parameters for a new setup (tests
	// only: the real ones take 64 MiB and a noticeable time per attempt).
	KDF *standalone.KDF
}

// App is the running program.
type App struct {
	// listeners are the program's listening sockets, one or two, which
	// together accept at most MaxConnections connections.
	listeners []net.Listener
	server    *http.Server
	api       *httpapi.Server
	auth      *standalone.Auth
	data      string
	// lock holds the data directory for this process (see lockDataDir).
	lock io.Closer
}

// CheckListen refuses any address that is not this computer's own loopback.
// This version has no protection fit for a network: no TLS of its own, and a
// sign-in meant for one person at one computer. The name "localhost" is
// accepted as a name for both loopback addresses; it is never resolved.
func CheckListen(addr string) (host, port string, err error) {
	host, port, err = net.SplitHostPort(addr)
	if err == nil && (host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")) {
		return host, port, nil
	}
	return "", "", fmt.Errorf("%s listens only on this computer's own address (127.0.0.1, [::1] or localhost), so %q is refused", product.Name, addr)
}

// DefaultDataDir is the directory the program keeps its store in when none is
// given: celikdbmanager in the user's own application data directory (see
// userDataDir: on Windows the local one, which is not copied to a server).
func DefaultDataDir() (string, error) {
	base, err := userDataDir()
	if err != nil {
		return "", fmt.Errorf("no data directory was given and the user's application data directory is unknown: %w", err)
	}
	return filepath.Join(base, "celikdbmanager"), nil
}

// boundToLoopback reports whether a listener's address is a loopback address.
// The program asks only for literal loopback addresses; what the system gave
// is checked after listening all the same, rather than trusted.
func boundToLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// New checks the configuration, starts listening and opens the store. It does
// not serve yet: see Serve.
//
// The data directory is resolved, checked and closed to other accounts (see
// openDataDir) and held for this process (see lockDataDir): a second program on
// the same directory is refused, so that neither overwrites what the other
// saved.
func New(cfg Config) (a *App, err error) {
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	plan, err := planListen(cfg.Listen)
	if err != nil {
		return nil, err
	}
	if cfg.Log == nil {
		cfg.Log = os.Stderr
	}
	if cfg.Data == "" {
		dir, err := DefaultDataDir()
		if err != nil {
			return nil, err
		}
		cfg.Data = dir
	}
	// The addresses are taken first, so that a start refused because the
	// port is taken leaves nothing behind, not even a new data directory.
	raw, err := hold(plan)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			closeAll(raw)
		}
	}()
	slots := make(connSlots, MaxConnections)
	listeners := make([]net.Listener, 0, len(raw))
	for _, l := range raw {
		if !boundToLoopback(l.Addr()) {
			return nil, fmt.Errorf("%s was asked to listen on %s, which the system gave as %s, not this computer's own address, so it does not start",
				product.Name, cfg.Listen, l.Addr())
		}
		listeners = append(listeners, &limitListener{Listener: l, slots: slots})
	}
	// The directory holds the store: it is resolved to its real path once,
	// made the program's own and closed to other accounts (see
	// openDataDir), and only that path is used from here on.
	cfg.Data, err = openDataDir(cfg.Data)
	if err != nil {
		return nil, err
	}
	lock, err := lockDataDir(cfg.Data)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = lock.Close()
		}
	}()
	if err := removeLeftovers(cfg.Data); err != nil {
		return nil, fmt.Errorf("the data directory %s cannot be cleaned: %w", cfg.Data, err)
	}

	reg, err := drivers.Registry()
	if err != nil {
		return nil, fmt.Errorf("a driver breaks the rules of the contract: %w", err)
	}
	kdf := standalone.RecommendedKDF
	if cfg.KDF != nil {
		kdf = *cfg.KDF
	}
	store, err := standalone.OpenStore(cfg.Data, kdf)
	if err != nil {
		return nil, err
	}
	auth := standalone.NewAuth(store, nil)

	// Before setup anybody who reaches the port could set the password: the
	// code made here (see SetupCode) is needed for it. It is written to a
	// file in the data directory, which only this account can read, and the
	// file is removed once setup has succeeded; at a start where the password
	// is set already, a file left from before is removed.
	if code := auth.NewSetupCode(); code != "" {
		if err := writeOwnFile(cfg.Data, setupCodeFile, []byte(code+"\n")); err != nil {
			return nil, fmt.Errorf("the setup code cannot be written to %s: %w", filepath.Join(cfg.Data, setupCodeFile), err)
		}
		dir := cfg.Data
		auth.WhenSetUp(func() { _ = removeOwnFile(dir, setupCodeFile) })
	} else if err := removeOwnFile(cfg.Data, setupCodeFile); err != nil {
		return nil, fmt.Errorf("the old setup code file %s cannot be removed: %w", filepath.Join(cfg.Data, setupCodeFile), err)
	}

	port := strconv.Itoa(raw[0].Addr().(*net.TCPAddr).Port)

	api := httpapi.New(httpapi.Options{
		Registry: reg,
		Auth:     auth,
		Port:     port,
		Hosts:    hostsFor(raw),
		Log:      cfg.Log,
		Web:      webui.FS(),
	})
	return &App{
		listeners: listeners,
		api:       api,
		auth:      auth,
		data:      cfg.Data,
		lock:      lock,
		server: &http.Server{
			Handler:           api,
			ReadHeaderTimeout: headerTimeout,
			// No write timeout: a console run may take minutes and is
			// bounded by its own limits instead. No server-wide read
			// timeout either: the API bounds the time for reading a
			// request's body itself and takes the deadline away once
			// the body is in, because a deadline left on the
			// connection would end the request's context and stop a
			// run that is still within its limits. The body is
			// limited to 1 MiB. The idle and header timeouts apply
			// only between requests and to a request's head, never
			// while a handler runs.
			IdleTimeout:    idleTimeout,
			MaxHeaderBytes: maxHeaderBytes,
			// The server's own messages (a recovered panic among them)
			// may quote what a request carried; the log holds only the
			// request lines.
			ErrorLog: log.New(io.Discard, "", 0),
		},
	}, nil
}

func closeAll(listeners []net.Listener) {
	for _, l := range listeners {
		_ = l.Close()
	}
}

// SetupCode is the one-time code that setting the administrator password
// needs, or "" when it is set already. It is kept in the program's memory and
// in the file SetupCodeFile until setup has succeeded.
func (a *App) SetupCode() string { return a.auth.SetupCode() }

// SetupCodeFile is the file that holds the setup code until setup has
// succeeded: setup-code.txt in the data directory.
func (a *App) SetupCodeFile() string { return filepath.Join(a.data, setupCodeFile) }

// URL is the address to open in a browser. It is always a literal address,
// never a name: http://127.0.0.1:P/, or http://[::1]:P/ when only ::1 is held.
func (a *App) URL() string {
	return "http://" + a.listeners[0].Addr().String() + "/"
}

// Announce writes what the person who started the program needs: where it
// runs and, before setup, where the setup code is. The code itself is written
// only when terminal says that w is a terminal: output that is collected (a
// service manager, a redirect into a file) would keep it in a log. Announce
// never writes to the request log.
func (a *App) Announce(w io.Writer, terminal bool) {
	fmt.Fprintf(w, "%s %s is running at %s (data in %s)\n", product.Name, product.Version, a.URL(), a.DataDir())
	code := a.SetupCode()
	if code == "" {
		return
	}
	fmt.Fprintf(w, "Set the administrator password at that address with the one-time setup code in the file %s\n", a.SetupCodeFile())
	if terminal {
		fmt.Fprintf(w, "Setup code: %s\n", code)
	}
}

// IsTerminal reports whether f is a terminal (a character device: a console,
// a terminal, or the null device), not a file or a pipe that collects output.
func IsTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// DataDir is the data directory in use.
func (a *App) DataDir() string { return a.data }

// Serve answers requests until ctx ends, then stops: the sign-in is ended,
// which closes every engine session and console, and the data directory is
// let go.
func (a *App) Serve(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(sweepEvery)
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
	errc := make(chan error, len(a.listeners))
	for _, l := range a.listeners {
		go func() { errc <- a.server.Serve(l) }()
	}

	var err error
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	close(done)
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Ending the sign-in first stops running statements, so the requests
	// waiting on them can finish before the server shuts down.
	a.auth.EndAll()
	_ = a.server.Shutdown(shutdown)
	_ = a.lock.Close()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}
