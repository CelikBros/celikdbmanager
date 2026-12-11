package postgres

import "strings"

// The identifier of a statement of the session's own consoles.
//
// A console sends a statement with the extended query protocol: Parse, Bind,
// Describe, Execute and Sync in one message (send). The server takes the
// statement's start again at each of Parse, Bind and Execute, and reports it
// to pg_stat_activity as query_start each time, the statement's state staying
// active throughout (postgres.c: SetCurrentStatementStartTimestamp before each
// of exec_parse_message, exec_bind_message and exec_execute_message, each of
// which calls pgstat_report_activity; "The Cumulative Statistics System",
// pg_stat_activity.query_start: "Time when the currently active query was
// started"). The statement is planned at Bind, so a list taken while it is
// planned gives a query_start that is gone once it runs: an Activity.ID made
// of it no longer matches the statement it names, and Stop answered not
// found for a statement that was still running (the program's lab test, once
// in twelve runs; TestAStatementListedWhileItIsPlannedIsStopped makes the
// planning seconds long).
//
// For a statement of the session's own consoles the driver knows when it is
// sent and when the server has answered its end (console.started, ended), so
// the ID keeps the start the list first gave it: every later list gives the
// same ID, and Stop cancels the console's statement while it is that one. A
// row of the list is taken for the console's statement (stampOf) when the
// console was running that same statement before the list was asked and
// after it was read; or when it had ended the one before and was running the
// next after, and the row's text is the beginning of the text the console
// sent: between the two, the connection runs only the round trip before the
// statement (Run; its own text, a SET of the time limit, or no statement at
// all) and the statement itself, the one before having ended (the lab's
// first run of the test: the list that first found the statement had been
// asked just before the console sent it). Any other row is given its own
// query_start, as any other's. Stop holds the console's stamp while it
// cancels, so that the console's statement cannot be followed by another
// before the cancel is sent: the console marks the end only after the server
// has answered it (ReadyForQuery) and sends nothing before. So the cancel
// reaches the statement named or a connection that is idle, which ignores it
// (postgres.c, ProcessInterrupts: a cancel while the backend reads a command
// is ignored), never the next statement (the third review's M1).
//
// Statements of other connections keep the exact rule (Stop): one listed
// while it was parsed or planned is not found by Stop once it runs, and the
// list shows it again with its new start.

// started marks the console's statement, of the text given, as sent (Run,
// just before send).
func (c *console) started(text string) {
	c.stampMu.Lock()
	c.seq++
	c.running, c.stamped, c.text = true, false, text
	c.stampMu.Unlock()
}

// ended marks the console's statement as answered to its end (finish).
func (c *console) ended() {
	c.stampMu.Lock()
	c.running = false
	c.stampMu.Unlock()
}

// ownRun is what Activity saw of one console of the session.
type ownRun struct {
	c       *console
	seq     uint64
	running bool
	text    string
}

// ownRuns returns the session's consoles by their server process's number,
// each with its statement as now.
func (s *session) ownRuns() map[int32]ownRun {
	s.mu.Lock()
	consoles := make([]*console, 0, len(s.consoles))
	for c := range s.consoles {
		consoles = append(consoles, c)
	}
	s.mu.Unlock()
	out := make(map[int32]ownRun, len(consoles))
	for _, c := range consoles {
		c.stampMu.Lock()
		out[int32(c.conn.PID())] = ownRun{c: c, seq: c.seq, running: c.running, text: c.text}
		c.stampMu.Unlock()
	}
	return out
}

// stampOf is the start an Activity.ID gives a row of the list whose process
// is a console of the session: the start first listed for the console's
// running statement, when the row is that statement (before and after, the
// console's state when the list was asked and when it was read; text, the
// row's text as the server gave it); the row's own start otherwise.
func stampOf(before, after map[int32]ownRun, pid int32, query int64, text string) int64 {
	b, ok := before[pid]
	a, ok2 := after[pid]
	if !ok || !ok2 || a.c != b.c || !a.running {
		return query
	}
	switch {
	case b.running && b.seq == a.seq:
	case !b.running && b.seq+1 == a.seq && text != "" && strings.HasPrefix(a.text, text):
	default:
		return query
	}
	c := a.c
	c.stampMu.Lock()
	defer c.stampMu.Unlock()
	if c.seq != a.seq || !c.running {
		return query
	}
	if !c.stamped {
		c.stamped, c.stamp = true, query
	}
	return c.stamp
}

// ownConsole returns the session's console whose server process has the
// number, or nil.
func (s *session) ownConsole(pid int32) *console {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.consoles {
		if int32(c.conn.PID()) == pid {
			return c
		}
	}
	return nil
}
