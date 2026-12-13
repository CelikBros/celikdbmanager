//go:build linux

package transfer

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// memoryLink is what /proc shows for a descriptor of a command file in memory.
const memoryLink = "/memfd:" + memoryFileName + " (deleted)"

// lookFurther writes, for the stand-in program, what a file it was handed is:
// its mode, whether it is a plain file, what its descriptor's path leads to,
// and whether it can be written.
func lookFurther(w io.Writer, path string) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		fmt.Fprintln(w, "file-stat-error", err)
		return
	}
	fmt.Fprintf(w, "file-mode %o\n", st.Mode&0o7777)
	fmt.Fprintln(w, "file-regular", st.Mode&unix.S_IFMT == unix.S_IFREG)
	link, err := os.Readlink(path)
	if err != nil {
		link = "error: " + err.Error()
	}
	fmt.Fprintln(w, "file-link", link)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		_, err = f.Write([]byte("x"))
		_ = f.Close()
	}
	if err != nil {
		fmt.Fprintln(w, "file-write refused")
	} else {
		fmt.Fprintln(w, "file-write allowed")
	}
}

// memoryCopies counts the descriptors of a process that are command files in
// memory.
func memoryCopies(pid string) int {
	dir := filepath.Join("/proc", pid, "fd")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return -1
	}
	n := 0
	for _, e := range entries {
		if link, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil && link == memoryLink {
			n++
		}
	}
	return n
}

// parentCopies writes, for the stand-in program, whether its parent (the
// runner) still holds a command file in memory: it looks for five seconds,
// so that a parent that closes its copies right after the start is seen
// closed, and one that keeps them for the whole run is seen open.
func parentCopies(w io.Writer) {
	ppid := strconv.Itoa(os.Getppid())
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := memoryCopies(ppid)
		if n == 0 {
			fmt.Fprintln(w, "parent-copies closed")
			return
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(w, "parent-copies open", n)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// descriptorsLookedAt: on Linux the stand-in program looks at the descriptors
// it inherited (handedDescriptors), the means by which the runner hands a
// command's files here (handFiles).
const descriptorsLookedAt = true

// handedDescriptors writes, for the stand-in program, each descriptor it holds
// that is a command file: a file in memory of the runner's making
// (memoryLink), or any plain file that holds a command file's content, as
// "fd:N". Opening /proc/self/fd/N opens the same file anew, from its start
// (proc(5)), so a descriptor's content is read without moving its offset.
func handedDescriptors() []string {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return []string{"fd:unreadable"}
	}
	var found []string
	for _, e := range entries {
		path := "/proc/self/fd/" + e.Name()
		if link, err := os.Readlink(path); (err == nil && link == memoryLink) || holdsSecret(path) {
			found = append(found, "fd:"+e.Name())
		}
	}
	return found
}

func count(lines []string, line string) int {
	n := 0
	for _, l := range lines {
		if l == line {
			n++
		}
	}
	return n
}

// On Linux the files are files in memory: the program reads each through
// /dev/fd/N, N counted from 3 in the order of the command's files; each is a
// plain file of mode 0600 that cannot be written; nothing is in the working
// directory (the data directory) while the program runs; the runner holds no
// copy once the program has started.
func checkHanded(t *testing.T, r LocalRunner, s seen) {
	t.Helper()
	if !slices.Equal(s.paths, []string{"/dev/fd/3", "/dev/fd/4"}) {
		t.Fatalf("the files were named %q, want /dev/fd/3 and /dev/fd/4", s.paths)
	}
	for _, line := range []string{"file-mode 600", "file-regular true", "file-link " + memoryLink, "file-write refused"} {
		if count(s.lines, line) != 2 {
			t.Fatalf("the program did not see %q for both files: %q", line, s.lines)
		}
	}
	if len(s.dir) != 0 {
		t.Fatalf("the data directory held %q while the program ran", s.dir)
	}
	if !s.has("parent-copies closed") {
		t.Fatalf("the runner kept its copies of the files while the program ran: %q", s.lines)
	}
}

// noneLeft checks that a run left nothing: no file in the data directory, no
// descriptor of a file in memory in the tool's process.
func noneLeft(t *testing.T, r LocalRunner) {
	t.Helper()
	if entries, err := os.ReadDir(r.Dir); err != nil || len(entries) != 0 {
		t.Fatalf("the data directory holds %v (%v)", entries, err)
	}
	if n := memoryCopies("self"); n != 0 {
		t.Fatalf("the tool holds %d files in memory after the run", n)
	}
}

// A file in memory is closed on exec (no other program the tool starts
// inherits it), of mode 0600, sealed with exactly the seals named, holds the
// content from its start, and cannot be written.
func TestAFileInMemoryIsSealedPrivateAndClosedOnExec(t *testing.T) {
	f, err := memoryFile(firstSecret)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd := f.Fd()
	flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
	if err != nil || flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("the descriptor is not closed on exec: %x %v", flags, err)
	}
	seals, err := unix.FcntlInt(fd, unix.F_GET_SEALS, 0)
	if err != nil || seals&memorySeals != memorySeals {
		t.Fatalf("seals %x (%v), want %x", seals, err, memorySeals)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(fd), &st); err != nil || st.Mode&0o7777 != 0o600 || st.Mode&unix.S_IFMT != unix.S_IFREG {
		t.Fatalf("mode %o (%v)", st.Mode, err)
	}
	data, err := io.ReadAll(f)
	if err != nil || string(data) != firstSecret {
		t.Fatalf("read %q (%v)", data, err)
	}
	if _, err := f.WriteAt([]byte("x"), 0); err == nil {
		t.Fatal("a sealed file was written")
	}
	if err := f.Truncate(0); err == nil || !strings.Contains(err.Error(), "operation not permitted") {
		t.Fatalf("a sealed file was cut: %v", err)
	}
}
