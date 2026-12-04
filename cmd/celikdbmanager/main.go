// Command celikdbmanager starts the program: it listens on this computer's own
// address and serves the web screens and their API.
//
//	celikdbmanager [-listen localhost:8480] [-data DIR]
//
// -listen takes a host and a port. The host "localhost" (the default) holds the
// port on both loopback addresses, 127.0.0.1 and ::1 (127.0.0.1 alone on a
// machine without IPv6), and the program answers to localhost, 127.0.0.1 and
// [::1]. A literal address, 127.0.0.1 or [::1], holds exactly that one, and the
// program then answers to that address only, not to localhost. The address
// printed at start is always the literal one.
//
// Where the program runs is written to standard output; the request log goes
// to standard error. Before the administrator password is set, the one-time
// setup code is kept in the file setup-code.txt in the data directory, and is
// written to standard output only when that is a terminal.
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
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "%s takes no arguments besides -listen and -data.\n", product.Name)
		os.Exit(2)
	}

	a, err := app.New(app.Config{Listen: *listen, Data: *data, Log: os.Stderr})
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
