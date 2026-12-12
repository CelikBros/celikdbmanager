package httpapi

import (
	"context"
	"time"
)

// answersOf is the bound on the answers whose size the data decide that are
// under way at once: Options.MaxAnswers, or maxAnswers.
//
// What the panel's way runs with (internal/app, panelAnswers) and why: by the
// arithmetic at maxAnswers, one such answer holds at most 16 MiB while it is
// written and at most 72 MiB at the instant its encoding ends, so two hold at
// most 144 MiB at that instant; with a row of at most 16 MiB read on each
// connection of the two answers (engine.OpenOptions.MaxRow), the bodies of the
// HTTP socket's connections and the program itself, the panel's way stays
// inside 256 MiB. Measured in the lab under the service unit's limits
// (release/lab/panel-service-check.sh, load).
func answersOf(o Options) int {
	if o.MaxAnswers > 0 {
		return o.MaxAnswers
	}
	return maxAnswers
}

// answersFullError is errTooManyAnswers with the bound that was reached.
type answersFullError struct{ n int }

func (e *answersFullError) Error() string { return errTooManyAnswers.Error() }

func (e *answersFullError) Unwrap() error { return errTooManyAnswers }

// answersFull is the refusal of an answer when every place is taken.
func (s *Server) answersFull() error { return &answersFullError{n: cap(s.answers)} }

// takeAnswer takes a place among the answers under way, at once, or, with
// Options.AnswerWait, waiting at most that long while ctx lasts. The caller
// gives the place back.
func (s *Server) takeAnswer(ctx context.Context) bool {
	select {
	case s.answers <- struct{}{}:
		return true
	default:
	}
	if s.answerWait <= 0 {
		return false
	}
	t := time.NewTimer(s.answerWait)
	defer t.Stop()
	select {
	case s.answers <- struct{}{}:
		return true
	case <-t.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// stableWords keeps of words those that are stable words (lower-case letters
// and "_"), as the API writes details; nil when none is.
func stableWords(words []string) []string {
	var out []string
	for _, w := range words {
		if plainName.MatchString(w) {
			out = append(out, w)
		}
	}
	return out
}
