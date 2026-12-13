package httpapi

import (
	"io"
	"io/fs"
	"net/netip"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/panel"
	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Options configure the server.
type Options struct {
	Registry *engine.Registry
	// Auth is the stand-alone sign-in: the server runs the stand-alone way
	// (see standaloneMode).
	Auth *standalone.Auth
	// Panel is the registry of the panel's sign-ins: the server runs the
	// panel's way (see panelMode). Exactly one of Auth and Panel is given.
	Panel *panel.Registry
	// Port is the port the program listens on. Only requests that name it
	// in their Host header are answered (see allowedHost).
	Port string
	// Hosts are the host names the Host header may name (see allowedHost):
	// the loopback addresses the program holds, written without brackets
	// ("127.0.0.1", "::1"), and "localhost" only when it holds both. The
	// first is the address a refusal tells the person to open. When empty,
	// the program is taken to hold both: 127.0.0.1, ::1 and localhost.
	Hosts []string
	// RequestLog receives the request log: one line per request, with its
	// method, path, status and duration only, bounded in length and in
	// number (see requestLog). Nil turns the request log off, which is how
	// the program runs unless it is started to find a problem.
	RequestLog io.Writer
	// Now is the clock for idle limits; time.Now when nil.
	Now func() time.Time
	// Web holds the built screens; nil or without index.html, a plain page
	// says they are not part of this build.
	Web fs.FS
	// ConsoleIdle overrides work.ConsoleIdle (tests).
	ConsoleIdle time.Duration
	// BodyTimeout overrides bodyTimeout (tests).
	BodyTimeout time.Duration
	// WriteWait overrides writeWait (tests).
	WriteWait time.Duration
	// WriteTotal overrides writeTotal (tests).
	WriteTotal time.Duration
	// SameAccount, when set, says whether the connection from peer to local
	// was made by the program's own account on this computer. It is set only
	// when the program listens on loopback addresses only and the system can
	// tell; then a plainly local request may set up without the setup code
	// (see setupCodeNeeded). Nil, setup always needs the code.
	SameAccount func(peer, local netip.AddrPort) bool
	// MaxAnswers overrides maxAnswers, the bound on the answers whose size
	// the data decide that are under way at once; zero keeps maxAnswers.
	// The panel's way runs with fewer, to live within its memory
	// (answers.go).
	MaxAnswers int
	// AnswerWait, when set, is how long a request for such an answer waits
	// for one of those places before it is refused with too_many_answers;
	// zero refuses it at once.
	AnswerWait time.Duration
	// Transfer configures exports and imports (see TransferOptions); with no
	// runner, the program offers neither. The panel's way offers neither
	// whatever it holds (transferOptions).
	Transfer TransferOptions
}
