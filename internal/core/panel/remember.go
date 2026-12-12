package panel

import (
	"errors"
	"time"
)

// The panel's door confirms every end it sends. An end may arrive before its
// registration reached the registry, or after the registration failed; a late
// registration with that binding must not then live with no window to use it.
// So every end keeps the hash of the binding it names for EndRemembered,
// whether it ended a sign-in or found none, and a registration whose binding
// is remembered is refused (ErrEndedBefore): when it arrives (add, under the
// registry's lock, once its fields passed and before any sign-in to the
// database is made for it), and again under the lock at the moment it would
// become live (signInNow, once the sign-in to the database succeeded; without
// a sign-in at registration, add is that moment too). Only the hash is kept,
// never the binding, and the time is read from the registry's clock.

// EndRemembered is how long an end's binding is remembered.
const EndRemembered = 300 * time.Second

// MaxRemembered bounds the bindings remembered at once. Only the panel reaches
// the control socket, and it ends at most what it registers (the registry
// holds at most MaxCap sign-ins, 256 by default) and what it gave up on: 4096
// ends in 300 seconds is more than thirteen a second, sustained. Each entry is
// a hash and a time, so the whole is a few hundred KiB at most. When it is
// full, the entries past their EndRemembered go first; an entry within its
// time is never dropped, and an end that finds no room says it is not
// remembered.
const MaxRemembered = 4096

// ErrEndedBefore refuses a registration whose binding an end named within
// EndRemembered: the panel ended it before, or while, it arrived.
var ErrEndedBefore = errors.New("an end for this binding came before the registration; nothing was registered")

// rememberLocked remembers h as ended at now, and reports whether it could:
// an entry that is there already starts its time again; a full memory first
// lets go of every entry past its time. r.mu is held.
func (r *Registry) rememberLocked(h Hash, now time.Time) bool {
	if _, ok := r.ended[h]; ok {
		r.ended[h] = now
		return true
	}
	if len(r.ended) >= r.maxRemembered {
		for k, at := range r.ended {
			if now.Sub(at) >= EndRemembered {
				delete(r.ended, k)
			}
		}
		if len(r.ended) >= r.maxRemembered {
			return false
		}
	}
	r.ended[h] = now
	return true
}

// rememberedLocked reports whether an end named h within EndRemembered of now.
// r.mu is held.
func (r *Registry) rememberedLocked(h Hash, now time.Time) bool {
	at, ok := r.ended[h]
	return ok && now.Sub(at) < EndRemembered
}

// EndBinding ends the sign-in whose binding has the hash h, if one is alive
// or signing in, waits for its work to close (at most endWait), and remembers
// h for EndRemembered either way. It reports whether a sign-in was ended and
// whether h is remembered (false only when the memory is full of entries
// within their time).
func (r *Registry) EndBinding(h Hash) (ended, remembered bool) {
	r.mu.Lock()
	remembered = r.rememberLocked(h, r.now())
	s := r.live[h]
	if s == nil {
		r.mu.Unlock()
		return false, remembered
	}
	done := r.endLocked(h, s)
	r.mu.Unlock()
	waitAll(done)
	return true, remembered
}

// EndPanelSessionRemembered is EndPanelSession, and also reports whether every
// binding it ended is remembered.
func (r *Registry) EndPanelSessionRemembered(panelSession string) (int, bool) {
	return r.endWhere(func(s *Signin) bool { return samePanelSession(s, panelSession) })
}

// EndAllRemembered is EndAll, and also reports whether every binding it ended
// is remembered.
func (r *Registry) EndAllRemembered() (int, bool) {
	return r.endWhere(func(*Signin) bool { return true })
}
