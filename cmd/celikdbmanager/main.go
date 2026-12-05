// Command celikdbmanager starts the program: it listens on this computer's own
// address and serves the web screens and their API.
//
//	celikdbmanager [-listen localhost:8480] [-data DIR] [-log-requests]
//
// -listen takes a host and a port. The host "localhost" (the default) holds the
// port on both loopback addresses, 127.0.0.1 and ::1 (127.0.0.1 alone on a
// machine without IPv6), and the program answers to localhost, 127.0.0.1 and
// [::1]. A literal address, 127.0.0.1 or [::1], holds exactly that one, and the
// program then answers to that address only, not to localhost. The address
// printed at start is always the literal one.
//
// -log-requests is for finding a problem: it writes a line for each request to
// standard error, with the request's method, path, status and duration and
// nothing else of it (never a query string, a header, a cookie or a body). A
// path is cut at 200 bytes, and at most 20 lines are written in any second;
// one line says how many requests beyond that were not logged. Without the
// flag, no request is logged.
//
// Where the program runs is written to standard output; why it could not start,
// or why it stopped with an error, is written to standard error. Neither holds
// anything a request or a database sent. Before the administrator password is
// set, the one-time setup code is kept in the file setup-code.txt in the data
// directory, and is written to standard output only when that is a terminal.
// On Windows and Linux a browser of the same account on this computer sets the
// password without it; a setup from another account, from another computer or
// through a proxy needs it, and so does every setup while the program runs as
// root, as one of Windows' service accounts or with an elevated token.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/CelikBros/celikdbmanager/internal/app"
	"github.com/CelikBros/celikdbmanager/internal/product"
)

func main() {
	listen := flag.String("listen", app.DefaultListen,
		"the host and port to listen on: localhost holds both loopback addresses, 127.0.0.1 or [::1] only that one")
	data := flag.String("data", "", "the data directory (default: celikdbmanager in the user's own application data directory)")
	logRequests := flag.Bool("log-requests", false,
		"for finding a problem: write a line for each request (method, path, status, duration; at most 20 a second) to standard error")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "%s takes no arguments besides its flags (-listen, -data, -log-requests).\n", product.Name)
		os.Exit(2)
	}

	cfg := app.Config{Listen: *listen, Data: *data}
	if *logRequests {
		cfg.RequestLog = os.Stderr
	}
	a, err := app.New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Standard output, not the request log's stream: the setup code is
	// written there only when it is a terminal, which nothing collects.
	a.Announce(os.Stdout, app.IsTerminal(os.Stdout))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := a.Serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
