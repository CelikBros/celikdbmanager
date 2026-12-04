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
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/httpapi"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/drivers"
	"github.com/CelikBros/celikdbmanager/internal/product"
	"github.com/CelikBros/celikdbmanager/internal/webui"
)

// DefaultListen is the address the program listens on unless told otherwise.
const DefaultListen = "127.0.0.1:8480"

// sweepEvery is how often idle sign-ins and consoles are looked for.
const sweepEvery = 15 * time.Second

// Config is what the program is started with.
type Config struct {
	// Listen is host:port. Only a loopback address is accepted.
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
	listener net.Listener
	server   *http.Server
	api      *httpapi.Server
	auth     *standalone.Auth
	data     string
	// lock holds the data directory for this process (see lockDataDir).
	lock io.Closer
}

// CheckListen refuses any address that is not this computer's own loopback.
// This version has no protection fit for a network: no TLS of its own, and a
// sign-in meant for one person at one computer.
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

// listen opens the listener; tests replace it.
var listen = net.Listen

// boundToLoopback reports whether a listener's address is a loopback address.
// "localhost" is resolved by the system, and what it resolves to is checked
// here, after listening, rather than trusted.
func boundToLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// New checks the configuration, opens the store and starts listening. It does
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
	if _, _, err := CheckListen(cfg.Listen); err != nil {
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
	// code printed at start (see SetupCode) is needed for it.
	auth.NewSetupCode()

	listener, err := listen("tcp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("%s cannot listen on %s: %w", product.Name, cfg.Listen, err)
	}
	if !boundToLoopback(listener.Addr()) {
		_ = listener.Close()
		return nil, fmt.Errorf("%s was asked to listen on %s, which the system gave as %s, not this computer's own address, so it does not start",
			product.Name, cfg.Listen, listener.Addr())
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())

	api := httpapi.New(httpapi.Options{
		Registry: reg,
		Auth:     auth,
		Port:     port,
		Log:      cfg.Log,
		Web:      webui.FS(),
	})
	return &App{
		listener: listener,
		api:      api,
		auth:     auth,
		data:     cfg.Data,
		lock:     lock,
		server: &http.Server{
			Handler:           api,
			ReadHeaderTimeout: 10 * time.Second,
			// No write timeout: a console run may take minutes and is
			// bounded by its own limits instead. No server-wide read
			// timeout either: the API bounds the time for reading a
			// request's body itself and takes the deadline away once
			// the body is in, because a deadline left on the
			// connection would end the request's context and stop a
			// run that is still within its limits. The body is
			// limited to 1 MiB.
			IdleTimeout:    2 * time.Minute,
			MaxHeaderBytes: 64 << 10,
			// The server's own messages (a recovered panic among them)
			// may quote what a request carried; the log holds only the
			// request lines.
			ErrorLog: log.New(io.Discard, "", 0),
		},
	}, nil
}

// SetupCode is the one-time code that setting the administrator password
// needs, or "" when it is set already. The program prints it where it was
// started; it is kept nowhere else.
func (a *App) SetupCode() string { return a.auth.SetupCode() }

// URL is the address to open in a browser.
func (a *App) URL() string {
	return "http://" + a.listener.Addr().String() + "/"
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
	errc := make(chan error, 1)
	go func() { errc <- a.server.Serve(a.listener) }()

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
