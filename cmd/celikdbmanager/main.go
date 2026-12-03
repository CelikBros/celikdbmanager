// Command celikdbmanager starts the program: it listens on this computer's own
// address and serves the web screens and their API.
//
//	celikdbmanager [-listen 127.0.0.1:8480] [-data DIR]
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
	listen := flag.String("listen", app.DefaultListen, "the loopback address and port to listen on")
	data := flag.String("data", "", "the data directory (default: celikdbmanager in the user's own application data directory)")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "%s takes no arguments besides -listen and -data.\n", product.Name)
		os.Exit(2)
	}

	a, err := app.New(app.Config{Listen: *listen, Data: *data})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "%s %s is running at %s (data in %s)\n", product.Name, product.Version, a.URL(), a.DataDir())
	if code := a.SetupCode(); code != "" {
		// Only the person who started the program sees this output, while
		// every account on the computer can reach the port.
		fmt.Fprintf(os.Stderr, "Setup code, asked for once when you set the administrator password: %s\n", code)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := a.Serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
