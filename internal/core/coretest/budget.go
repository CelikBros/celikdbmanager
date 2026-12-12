package coretest

import (
	"context"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Users the stub engine answers OpenWith for as a real server would answer the
// panel's way: PrivilegedUser is let in and then refused as privileged when
// the options ask it (with the details PrivilegedDetails); LimitedUser and
// UnreachableUser are refused before any sign-in, as a server at its limit of
// connections and an address nobody answers at are.
const (
	PrivilegedUser  = "privileged"
	LimitedUser     = "limited"
	UnreachableUser = "unreachable"
)

// PrivilegedDetails are the details of the stub's refusal of PrivilegedUser.
var PrivilegedDetails = []string{"superuser", "create_database"}

// OpenWith is Open under the options of a sign-in. It keeps what it was asked
// (OpenOptions); the stub keeps no budget of connections.
func (d Driver) OpenWith(ctx context.Context, target engine.Target, secrets engine.Secrets, o engine.OpenOptions) (engine.Session, error) {
	d.mu.Lock()
	d.openOptions = append(d.openOptions, o)
	d.mu.Unlock()
	switch target.Values["user"] {
	case LimitedUser:
		return nil, &engine.Error{Code: engine.CodeConnectionLimit, State: "53300", Position: -1,
			Message: "too many connections for role \"limited\""}
	case UnreachableUser:
		return nil, &engine.Error{Code: engine.CodeUnreachable, Position: -1, Message: "connection refused"}
	}
	s, err := d.Open(ctx, target, secrets)
	if err != nil {
		return nil, err
	}
	if o.RefusePrivileged && target.Values["user"] == PrivilegedUser {
		_ = s.Close()
		return nil, &engine.Error{Code: engine.CodePrivileged, Position: -1, Details: append([]string(nil), PrivilegedDetails...),
			Message: "the database user's rights reach beyond its own databases"}
	}
	return s, nil
}

// OpenOptions returns the options of every OpenWith so far, in order.
func (d Driver) OpenOptions() []engine.OpenOptions {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]engine.OpenOptions(nil), d.openOptions...)
}
