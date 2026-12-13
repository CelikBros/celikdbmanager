package mariadb

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/core/transfer"
	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// localFileStandIn signs any client in and answers each query with a request
// for a local file ("LOCAL INFILE Request": 0xFB and the file's name). It
// returns its address and, once the client went, the queries it got and what
// the client sent back to the requests.
func localFileStandIn(t *testing.T, name string) (string, func() ([]string, []byte)) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		queries []string
		back    []byte
	}
	done := make(chan result, 1)
	go func() {
		defer l.Close()
		var r result
		defer func() { done <- r }()
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		w := &wire{c: c}
		w.hello("mysql_native_password", false)
		if w.read() == nil {
			return
		}
		w.write([]byte{0, 0, 0, 2, 0, 0, 0})
		for range 10 {
			p := w.read()
			if len(p) == 0 || p[0] == 1 { // gone, or COM_QUIT
				return
			}
			if p[0] != 3 { // not COM_QUERY: OK
				w.write([]byte{0, 0, 0, 2, 0, 0, 0})
				continue
			}
			r.queries = append(r.queries, string(p[1:]))
			w.write(append([]byte{0xfb}, name...))
			// The file's packets and an empty one, or the empty one alone.
			for range 1000 {
				q := w.read()
				if q == nil {
					return
				}
				r.back = append(r.back, q...)
				if len(q) == 0 {
					break
				}
			}
			w.write([]byte("\xff\x15\x04#HY000the stand-in is done"))
		}
	}()
	return l.Addr().String(), func() ([]string, []byte) {
		select {
		case r := <-done:
			return r.queries, r.back
		case <-time.After(30 * time.Second):
			t.Fatal("the stand-in server never finished")
			return nil, nil
		}
	}
}

// TestTheDumpSendsNoLocalFile: mariadb-dump has no option that refuses a
// server's request for a local file (its --help names none; the import's
// client is given --local-infile=0), so the export rests on its client
// library alone there. A server that answers the dump's queries with a
// request for a file of the tool's machine (here a stand-in reached by the
// export's own command, only its address changed) gets nothing of it.
func TestTheDumpSendsNoLocalFile(t *testing.T) {
	env := lab(t)
	if runtime.GOOS != "linux" {
		t.Skip("the lab's client programs run on Linux")
	}
	ctx := context.Background()
	const content = "cdmtest-a-file-of-the-tools-machine"
	local := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(local, []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const db = "cdmtest_localfile"
	asRoot(t, env, "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
	t.Cleanup(func() { asRoot(t, env, "DROP DATABASE IF EXISTS "+db) })
	s, err := New().Open(ctx, network(env, env["USER"], tlsOff), password(env["PASSWORD"]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	cmd, err := s.(engine.Transfers).Export(ctx, engine.ExportRequest{Database: engine.Path{db}, Content: engine.ContentBoth})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{local, "/dev/fd/3"} {
		t.Run(name, func(t *testing.T) {
			addr, result := localFileStandIn(t, name)
			host, port, _ := net.SplitHostPort(addr)
			c := cmd
			c.Args = nil
			moved := 0
			for _, a := range cmd.Args {
				switch {
				case strings.HasPrefix(a.Text, "--host="):
					a.Text, moved = "--host="+host, moved+1
				case strings.HasPrefix(a.Text, "--port="):
					a.Text, moved = "--port="+port, moved+1
				}
				c.Args = append(c.Args, a)
			}
			if moved != 2 {
				t.Fatalf("the export's command has no address to move: %v", cmd.Args)
			}
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			var out bytes.Buffer
			var said []string
			runErr := transfer.LocalRunner{Dir: t.TempDir()}.Run(rctx, c, nil, &out, func(l string) { said = append(said, l) })
			queries, back := result()
			if len(queries) == 0 {
				t.Fatalf("the dump sent the stand-in no query (%v; it said %q): the case proves nothing", runErr, said)
			}
			if bytes.Contains(back, []byte(content)) || bytes.Contains(back, []byte(signinSecret)) || len(back) > 0 {
				t.Errorf("the dump answered the request for %s with %q", name, back)
			}
			if runErr == nil {
				t.Error("the dump ended well against the stand-in")
			}
		})
	}
}
