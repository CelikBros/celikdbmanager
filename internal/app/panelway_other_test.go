//go:build !linux

package app

import (
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/product"
)

// Off Linux the program cannot read who made a connection to a socket, and
// the panel way does not start, with one plain sentence saying why.
func TestThePanelWayRefusesToStartOffLinux(t *testing.T) {
	_, err := NewPanel(PanelConfig{AllowedUser: "1000", HTTPSocket: "h.sock", ControlSocket: "c.sock"})
	if err == nil || !strings.Contains(err.Error(), "only on Linux") || !strings.Contains(err.Error(), product.Name) ||
		strings.Count(err.Error(), ". ") > 0 {
		t.Fatalf("off Linux: %v", err)
	}
}
