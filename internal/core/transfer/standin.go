package transfer

import (
	"context"
	"io"
	"sync"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// StandIn is a Runner that starts no program: it takes the place of the client
// programs in tests of the core. It checks every command as a runner must, and
// does what its functions say.
type StandIn struct {
	// Versions holds the first line each program answers a probe with; a
	// program not in it is missing.
	Versions map[string]string
	// Blocked names the programs that are there but that the system does
	// not let the tool start: a probe and a run of one answer a
	// *BlockedError, as LocalRunner does under a sandbox that executes
	// nothing but the tool.
	Blocked map[string]bool
	// Do does the work of a run: it writes the export to out, reads the
	// import from in, writes messages to log. Files holds each command file's
	// content by its name, as the program would read it. Nil reads the
	// import to its end, as a program that reads its input does, and does
	// nothing more.
	Do func(ctx context.Context, c engine.Command, files map[string]string, in io.Reader, out io.Writer, log func(string)) error

	mu   sync.Mutex
	runs []engine.Command
}

// Probe implements Runner.
func (s *StandIn) Probe(ctx context.Context, c engine.Command) (string, error) {
	program := c.Program
	if err := ctx.Err(); err != nil {
		return "", err
	}
	line, ok := s.Versions[program]
	switch {
	case !ok:
		return "", &MissingError{Program: program}
	case s.Blocked[program]:
		return "", &BlockedError{Program: program}
	}
	return line, nil
}

// Run implements Runner.
func (s *StandIn) Run(ctx context.Context, c engine.Command, in io.Reader, out io.Writer, log func(string)) error {
	if err := engine.CheckCommand(c); err != nil {
		return err
	}
	if _, ok := s.Versions[c.Program]; !ok {
		return &MissingError{Program: c.Program}
	}
	if s.Blocked[c.Program] {
		return &BlockedError{Program: c.Program}
	}
	s.mu.Lock()
	s.runs = append(s.runs, c)
	s.mu.Unlock()
	files := make(map[string]string, len(c.Files))
	for _, f := range c.Files {
		files[f.Name] = f.Content.Reveal()
	}
	if c.Input != engine.StreamFile {
		in = nil
	}
	if c.Output != engine.StreamFile {
		out = io.Discard
	}
	if s.Do == nil {
		if in != nil {
			if _, err := io.Copy(io.Discard, in); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	err := s.Do(ctx, c, files, in, out, log)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Runs returns the commands run so far.
func (s *StandIn) Runs() []engine.Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]engine.Command(nil), s.runs...)
}
