//go:build linux

package transfer

import (
	"errors"
	"io"
	"os"
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// memoryFileName is the name the kernel shows for a command file in memory
// (in /proc/PID/fd, as "/memfd:transfer-private (deleted)"); it names no file
// of any file system.
const memoryFileName = "transfer-private"

// memorySeals are the seals a command file in memory carries once its content
// is written: it can no longer shrink, grow or be written, and no seal can be
// taken off or added (fcntl(2), "File Sealing").
const memorySeals = unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE | unix.F_SEAL_SEAL

// handFiles hands a command's files to the program as files in memory (see
// Runner.Run): each is made with memfd_create(2), closed to every other
// account (mode 0600: a client program may refuse a password file with any
// right for the group or others, or one that is not a plain file, which a
// file in memory is; another ignores an option file every account may
// write), written, sealed, and inherited by the program as its descriptor
// 3+i, named to it by /dev/fd/3+i. Opening that path opens the same file in
// memory anew, from its start. Nothing is written in dir.
func handFiles(_ string, files []engine.CommandFile) (*handedFiles, error) {
	h := &handedFiles{paths: make(map[string]string, len(files))}
	for i, f := range files {
		mf, err := memoryFile(f.Content.Reveal())
		if err != nil {
			h.release()
			return nil, err
		}
		h.extra = append(h.extra, mf)
		h.paths[f.Name] = "/dev/fd/" + strconv.Itoa(3+i)
	}
	return h, nil
}

// memoryFile makes one sealed file in memory that holds content. The
// descriptor is closed on exec (MFD_CLOEXEC), so that no other program the
// tool starts meanwhile inherits it; exec.Cmd.ExtraFiles hands it to the one
// program it is for. A kernel older than 6.3 does not know MFD_NOEXEC_SEAL
// (memfd_create(2)): the file is then made without it, and its mode 0600
// leaves it not executable all the same.
func memoryFile(content string) (*os.File, error) {
	fd, err := unix.MemfdCreate(memoryFileName, unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING|unix.MFD_NOEXEC_SEAL)
	if errors.Is(err, unix.EINVAL) {
		fd, err = unix.MemfdCreate(memoryFileName, unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), memoryFileName)
	err = unix.Fchmod(fd, 0o600)
	if err == nil {
		_, err = io.WriteString(f, content)
	}
	if err == nil {
		_, err = unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, memorySeals)
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
