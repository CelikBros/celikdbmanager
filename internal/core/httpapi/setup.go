package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

// The setup rule: when setting the administrator password needs the one-time
// setup code.
//
// The owner's decision of 5 December 2026: the code is asked only when the
// program can be reached from another computer; reached only from its own
// computer, the first screen asks for the password and for no code. A request
// may set up without the code only when it is plainly local, which is when
// every one of these holds:
//
//   - the program listens on loopback addresses only and the system can tell
//     which account made a loopback connection (Options.SameAccount is set);
//   - the request arrived on a loopback address, at the program's port;
//   - its peer is a loopback address;
//   - its Host header names localhost, 127.0.0.1 or [::1], one the program
//     answers to (allowedHost), with the program's port written out;
//   - it carries no header that a proxy or a tunnel adds (forwardedBy);
//   - the connection was made by the program's own account (SameAccount).
//
// Anything else needs the code, with the same checks and limits as before. A
// wrong guess falls on the side of asking for it.
//
// Why the account, beside the rest: listening on loopback is not a boundary. A
// reverse proxy on the same computer connects from a loopback address, and in
// its plainest configuration it writes the program's own address into Host and
// adds no header of its own; a client on its other side can send any Origin.
// Such a request looks plainly local by everything it carries. The proxy runs
// under an account of its own, and the person's browser under the person's,
// which on the person's computer is the account the program runs under.
// Whoever runs under that account can read the code's file (the data directory
// is closed to every other account), so setup without the code gives it
// nothing it does not have.
//
// Other addresses of 127.0.0.0/8: the program holds 127.0.0.1 and ::1 only,
// and the Host check refuses any other name before a route is reached, so no
// other loopback name is taken. A peer anywhere in 127.0.0.0/8 is taken as
// loopback: only this computer can be that peer, and the account decides.
//
// Known and left: a proxy or a tunnel that runs under the program's own account
// and adds none of the headers below (a plain forwarding of the port, one made
// by a remote shell included) makes the requests it passes look plainly local.

// forwardedHeaders are headers that proxies, load balancers and tunnels add to
// say whom they passed a request for, how it reached them, or that it passed
// through them. A browser sends none of them by itself, and the screens set
// none. Names are compared without regard to case. Forwarded (RFC 7239) and
// X-Real-IP are matched by forwardedParts.
var forwardedHeaders = []string{
	"via",             // RFC 9110, section 7.6.3
	"cdn-loop",        // RFC 8586
	"x-host",          // the original Host, by some proxies
	"x-url-scheme",    // the original scheme
	"x-scheme",        // the original scheme
	"front-end-https", // the original scheme was HTTPS
	"x-request-id",    // a request's mark, added by proxies and load balancers
	"traceparent",     // the Trace Context header, added by tracing proxies
}

// forwardedParts are parts of header names that mark the same: Forwarded,
// X-Forwarded-For, -Host, -Proto, -Port, -Server, -Ssl and their variants,
// X-Real-IP, the client address headers of content networks and load
// balancers (X-Client-IP, True-Client-IP, X-Cluster-Client-IP, a vendor's
// ...-Connecting-IP or ...-ClientIP), X-Original-URL, -Host and
// -Forwarded-For, and the headers a proxy adds about its own user.
var forwardedParts = []string{
	"forwarded",
	"real-ip",
	"client-ip",
	"clientip",
	"connecting-ip",
	"original-",
	"proxy",
}

// forwardedBy reports whether a request carries a header that a proxy or a
// tunnel adds (forwardedHeaders, forwardedParts).
func forwardedBy(r *http.Request) bool {
	for name := range r.Header {
		lower := strings.ToLower(name)
		for _, h := range forwardedHeaders {
			if lower == h {
				return true
			}
		}
		for _, part := range forwardedParts {
			if strings.Contains(lower, part) {
				return true
			}
		}
	}
	return false
}

// loopbackHost reports whether the request's Host header names localhost,
// 127.0.0.1 or [::1] with the program's port written out, and is one the
// program answers to.
func (s *Server) loopbackHost(r *http.Request) bool {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != s.port {
		return false
	}
	if !strings.EqualFold(host, "localhost") && host != "127.0.0.1" && host != "::1" {
		return false
	}
	return s.allowedHost(r)
}

// connectionEnds returns the two ends of the connection a request came over,
// the peer's and the program's own, when both are loopback addresses and the
// program's own is at its port.
func (s *Server) connectionEnds(r *http.Request) (peer, local netip.AddrPort, ok bool) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return peer, local, false
	}
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	tcp, isTCP := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !isTCP {
		return peer, local, false
	}
	local = tcp.AddrPort()
	local = netip.AddrPortFrom(local.Addr().Unmap(), local.Port())
	if !peer.Addr().IsLoopback() || !local.Addr().IsLoopback() || strconv.Itoa(int(local.Port())) != s.port {
		return peer, local, false
	}
	return peer, local, true
}

// setupCodeNeeded reports whether a setup made by this request needs the setup
// code: true unless the request is plainly local (see the setup rule above).
// The cheap checks come first; the account is asked last.
func (s *Server) setupCodeNeeded(r *http.Request) bool {
	if s.sameAccount == nil || !s.loopbackHost(r) || forwardedBy(r) {
		return true
	}
	peer, local, ok := s.connectionEnds(r)
	if !ok {
		return true
	}
	return !s.sameAccount(peer, local)
}
