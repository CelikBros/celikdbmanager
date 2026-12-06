package panel

import "time"

// TouchBinding is the presence of a sign-in as the panel's door reports it on
// the control socket: the sign-in whose binding has the hash h has its idle
// limit restarted, exactly as the person's own presence report restarts it
// (Signin.Touch), and the times left of its idle limit and of its life are
// returned. It reports false, and changes nothing, when no sign-in holds the
// binding: ended, never registered, or still signing in to its database. A
// sign-in past a limit already is ended, as Touch ends it, but not waited
// for: the door's presence is answered at once, and waits for no work.
func (r *Registry) TouchBinding(h Hash) (idle, life time.Duration, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.live[h]
	if s == nil || s.pending {
		return 0, 0, false
	}
	now := r.now()
	if s.over(now) {
		r.endLocked(h, s)
		return 0, 0, false
	}
	s.last = now
	return s.idle, s.life - now.Sub(s.started), true
}
