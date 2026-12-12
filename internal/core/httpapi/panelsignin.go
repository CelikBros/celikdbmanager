package httpapi

import (
	"context"

	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/core/work"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// PanelMaxRow is the bound of one row a sign-in of the panel's way takes from
// the database server (engine.OpenOptions.MaxRow): the budget of one answer,
// 16 MiB, since no answer holds more of a row than that. The drivers' own
// bound, 64 MiB, is for the stand-alone way, whose memory is the computer's.
const PanelMaxRow = 16 << 20

// newPanelMode returns the panel's way over reg, and makes every registration
// sign in to its database before it is answered (signIn).
func newPanelMode(s *Server, reg *panel.Registry) *panelMode {
	m := &panelMode{s: s, reg: reg}
	reg.SetSignIn(m.signIn)
	return m
}

// openOptions are what every session of a sign-in is opened with: the
// sign-in's budget of connections, with the contract's wait for one; the
// refusal of a privileged database user; the bound of one row; the databases
// the registration lists, the only ones the session may reach.
func openOptions(si *panel.Signin) engine.OpenOptions {
	return engine.OpenOptions{Connections: si.Connections(), Wait: engine.ConnectionWait, RefusePrivileged: true, MaxRow: PanelMaxRow,
		Databases: si.Databases()}
}

// signIn is the registry's sign-in at registration (panel.Registry.SetSignIn):
// it makes the sign-in's workspace, attaches it, and opens the one connection
// in it, so that the session the registration opened is the one the first
// request uses. What it answers is the driver's error, or the workspace's.
func (m *panelMode) signIn(ctx context.Context, si *panel.Signin) error {
	if si.Attach(m.newWorkspace(si)) == nil {
		return work.ErrEnded
	}
	ws, ok := si.Attached().(*work.Workspace)
	if !ok {
		return work.ErrEnded
	}
	_, _, err := ws.Session(ctx, si.Connection().ID)
	return err
}
