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
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/httpapi"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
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
	// writeWait, when not zero, replaces the API's own bound on each write
	// of an answer (httpapi's writeWait); only tests set it.
	writeWait time.Duration
)

// maxHeaderBytes bounds a request's head (Go's server allows 4096 bytes more).
//
// It must be larger than the most cookie bytes a browser sends to one host: a
// page on another port of 127.0.0.1 sets cookies the browser sends here too
// (cookies do not keep ports apart), and a head over the bound is refused with
// 431 before the program sees it, which would keep the person out for as long
// as those cookies live. What browsers keep for one host:
//
//   - Chromium (Chrome, Edge): 180 cookies a key, the key being the host for
//     an IP address (net/cookies/cookie_monster.cc, kDomainMaxCookies = 180,
//     and cookie_monster.h on the key), each of at most 4096 bytes of name
//     and value (net/cookies/parsed_cookie.h, kMaxCookieNamePlusValueSize).
//     Partitioned cookies add at most 10240 bytes a partition
//     (kPerPartitionDomainMaxCookieBytes).
//   - Firefox: 180 cookies a host (netwerk/cookie/CookieCommons.h,
//     kMaxCookiesPerHost, the pref network.cookie.maxPerHost), each of at
//     most 4096 bytes of name and value (netwerk/cookie/CookieValidation.cpp,
//     kMaxBytesPerCookie).
//   - Safari (WebKit on Apple systems, cookies kept by the system's network
//     library): no published count a host; WebKit says it bounds the size of
//     the Cookie header it sends instead (WebKit bug 19148, comment 6; the
//     WebKit blog's "Intelligent Tracking Prevention 2.1"), without a figure.
//
// So Chromium and Firefox send at most 180 × (4096 + "=" + "; ") = 737,820
// bytes of cookies, about 750 KB with Chromium's partitioned ones and the other
// headers. 1 MiB leaves about 290 KB beyond that. For Safari no figure is
// published, so this bound cannot be proved against it; what Safari does when
// its own bound is reached is to leave cookies out of the header, which may
// leave out the program's own and so sign the person out, as overwriting the
// cookie from another port already can (see httpapi's standaloneMode.session).
//
// What it costs: each of MaxConnections connections may make the server hold
// a head of this size while it arrives and while its request runs
// (TestTheMostConnectionsHoldBoundedMemory measures it).
const maxHeaderBytes = 1 << 20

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
	// RequestLog receives the request log, which is for finding a problem:
	// one line per request, bounded in length and in number (see httpapi's
	// requestLog). Nil, the default, turns it off.
	RequestLog io.Writer
	// KDF overrides the key derivation parameters for a new setup (tests
	// only: the real ones take 64 MiB and a noticeable time per attempt).
	KDF *standalone.KDF
	// Transfer sets the limits of exports and imports (the largest file, the
	// time limits, how long a finished job is kept); transfer.DefaultLimits
	// when nil.
	Transfer *transfer.Limits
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
	// localSetup says that setup may be made without the code by a request
	// from this computer's own account (see localSetupCheck).
	localSetup bool
	// lock holds the data directory for this process (see lockDataDir) and
	// in its place (see openDataDir); closing it lets both go.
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
	// openDataDir), and only that path is used from here on. It is held
	// until the program stops.
	data, err := openDataDir(cfg.Data)
	if err != nil {
		return nil, err
	}
	cfg.Data = data.path
	defer func() {
		if err != nil {
			// A refusal leaves nothing behind that this start made: the
			// program's own files in a directory it made, and the
			// directories themselves.
			_ = data.Close()
			if len(data.made) > 0 {
				_ = removeOwnFile(data.path, setupCodeFile)
				_ = removeOwnFile(data.path, lockFile)
				data.removeMade()
			}
		}
	}()
	lock, err := lockDataDir(cfg.Data)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = lock.Close()
		}
	}()
	if err := removeTransferFiles(cfg.Data); err != nil {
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
	// code made here (see SetupCode) is needed for it, except by a request
	// from this computer's own account (see localSetupCheck). It is written
	// to a file in the data directory, which only this account can read, and
	// the file is removed once setup has succeeded; at a start where the
	// password is set already, a file left from before is removed.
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
	// The code is made and written above in every case, so that a setup
	// from another computer or through a proxy can still be finished; a
	// request from this computer's own account may leave it out (see
	// localSetupCheck and httpapi's setupCodeNeeded).
	sameAccount := localSetupCheck(raw)

	limits := transfer.DefaultLimits
	if cfg.Transfer != nil {
		limits = *cfg.Transfer
	}
	api := httpapi.New(httpapi.Options{
		// The files of exports and imports live in the data directory, which
		// is closed to other accounts, and the client programs are those of
		// this computer (see transfer.LocalRunner).
		Transfer: httpapi.TransferOptions{Dir: cfg.Data, Runner: transfer.LocalRunner{Dir: cfg.Data, Home: clientHome(cfg.Data)},
			Limits: limits},
		Registry:    reg,
		Auth:        auth,
		Port:        port,
		Hosts:       hostsFor(raw),
		RequestLog:  cfg.RequestLog,
		Web:         webui.FS(),
		WriteWait:   writeWait,
		SameAccount: sameAccount,
	})
	return &App{
		listeners:  listeners,
		api:        api,
		auth:       auth,
		data:       cfg.Data,
		localSetup: sameAccount != nil,
		lock:       closers{lock, data},
		server: &http.Server{
			Handler:           api,
			ReadHeaderTimeout: headerTimeout,
			// No write timeout: a console run may take minutes and is
			// bounded by its own limits instead; the API gives each
			// write of an answer its own deadline when it is made
			// (httpapi's writeWait), so a client that never reads
			// cannot hold a connection for ever. No server-wide read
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
			// The server's own messages are not written anywhere. Left
			// nil, they would go to the standard logger, which writes
			// to standard error without a bound, and they may quote
			// what a request carried: a recovered handler panic with
			// its stack, an accept error, a broken TLS handshake, a
			// superfluous WriteHeader. A connection's protocol errors
			// are answered to the connection itself and not logged.
			ErrorLog: log.New(io.Discard, "", 0),
		},
	}, nil
}

// closers closes each of its members, in order.
type closers []io.Closer

func (cs closers) Close() error {
	var errs []error
	for _, c := range cs {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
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
// runs and, before setup, how to set the administrator password. Where a
// request from this computer's own account may set up without the code (see
// localSetupCheck), it says to open the address and choose the password, and
// names the code's file as what a setup from anywhere else needs; otherwise it
// names the file as what setup needs. The code itself is written only when
// terminal says that w is a terminal: output that is collected (a service
// manager, a redirect into a file) would keep it in a log. Announce never
// writes to the request log.
func (a *App) Announce(w io.Writer, terminal bool) {
	fmt.Fprintf(w, "%s %s is running at %s (data in %s)\n", product.Name, product.Version, a.URL(), a.DataDir())
	code := a.SetupCode()
	if code == "" {
		return
	}
	if a.localSetup {
		fmt.Fprintf(w, "Open that address in a browser on this computer and choose the administrator password.\n")
		fmt.Fprintf(w, "A setup from another account, from another computer or through a proxy needs the one-time setup code in the file %s\n", a.SetupCodeFile())
	} else {
		fmt.Fprintf(w, "Set the administrator password at that address with the one-time setup code in the file %s\n", a.SetupCodeFile())
	}
	if terminal {
		fmt.Fprintf(w, "Setup code: %s\n", code)
	}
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
	a.api.Close()
	_ = a.lock.Close()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}
