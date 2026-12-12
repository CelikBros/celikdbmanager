//go:build !linux

package app

import (
	"fmt"
	"runtime"

	"github.com/CelikBros/celikdbmanager/internal/product"
)

// openPanelSockets refuses: the panel way needs the user id of the process at
// the other end of each connection to its sockets, which the program reads only
// on Linux (SO_PEERCRED), and it puts nothing weaker in its place.
func openPanelSockets(PanelConfig) (*panelSockets, error) {
	return nil, fmt.Errorf("%s runs the panel way only on Linux, where it can tell which account made each connection to its sockets; this system is %s",
		product.Name, runtime.GOOS)
}
