//go:build windows

package standalone

import (
	"errors"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// The flags of MoveFileExW the store's replace passes (the Win32 API's
// documentation of MoveFileExW; the syscall package names neither):
//
//   - MOVEFILE_REPLACE_EXISTING (0x1), as os.Rename passes it;
//   - MOVEFILE_WRITE_THROUGH (0x8): "the function does not return until the
//     file is actually moved on the disk". The documentation spells out what it
//     guarantees for a move done as a copy and a delete (the copy is flushed
//     before the function returns); for a rename within one volume, which this
//     is, it promises no more than that sentence.
const (
	moveFileReplaceExisting = 0x1
	moveFileWriteThrough    = 0x8
	replaceFlags            = moveFileReplaceExisting | moveFileWriteThrough
)

// moveFileEx is MoveFileExW of the system's kernel32.dll (a known DLL, which
// the system loads from its own folder only).
var moveFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

// The errors a replace is tried again on (the Win32 API's documentation,
// "System Error Codes (0-499)"):
//
//   - ERROR_ACCESS_DENIED (5), "Access is denied.": what MoveFileExW answers
//     when the store file is open in another program that did not let others
//     delete it (a backup, an indexing or a scanning program reading it);
//   - ERROR_SHARING_VIOLATION (32), "The process cannot access the file
//     because it is being used by another process.".
//
// ERROR_ACCESS_DENIED is also the answer for a file the account may not
// replace; that is tried again as well, and fails after the waits.
const (
	errorAccessDenied     = syscall.Errno(5)
	errorSharingViolation = syscall.Errno(32)
)

// replaceWaits are the waits between the tries of a replace that another
// program's open handle stops: seven tries in about 1.5 seconds in all,
// enough for a program that reads the file and lets go of it.
var replaceWaits = []time.Duration{
	25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond,
	200 * time.Millisecond, 400 * time.Millisecond, 700 * time.Millisecond,
}

// replaceFile renames from over to in one step, as os.Rename does, and does
// not return before the move is on the disk. While another program holds the
// store file or the new file open, it tries again for about 1.5 seconds
// (replaceWaits).
//
// When it still fails, the save fails as a whole: the store in memory and on
// disk stay as they were, and the person sees the save, the delete or the
// password change refused with "the tool failed to do this; nothing more is
// known" (500, internal_error). The same action done again once the other
// program has let go of the file goes through. The new file is removed
// (removeFile, with the same waits); if another program still holds it
// then, it stays until the store is next opened, which removes it
// (removeLeftovers).
func replaceFile(from, to string) error {
	if err := tryAgain(func() error { return moveFile(from, to) }); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// removeFile removes name, and tries again while another program holds it
// open, as replaceFile does.
func removeFile(name string) error {
	return tryAgain(func() error { return os.Remove(name) })
}

// tryAgain runs op, and runs it again after each of replaceWaits for as long
// as it fails with the errors of another program's handle.
func tryAgain(op func() error) error {
	err := op()
	for _, wait := range replaceWaits {
		if !errors.Is(err, errorAccessDenied) && !errors.Is(err, errorSharingViolation) {
			break
		}
		time.Sleep(wait)
		err = op()
	}
	return err
}

// moveFile is one MoveFileExW with replaceFlags.
func moveFile(from, to string) error {
	f, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	if err := moveFileEx.Find(); err != nil {
		return err
	}
	ok, _, errno := moveFileEx.Call(uintptr(unsafe.Pointer(f)), uintptr(unsafe.Pointer(t)), replaceFlags)
	if ok == 0 {
		if errno == nil || errno == syscall.Errno(0) {
			return syscall.EINVAL
		}
		return errno
	}
	return nil
}
