package transfer

import (
	"errors"
	"sync"
)

// Disk bounds the bytes the files of jobs hold on disk across every manager
// that uses it (Limits.MaxDisk): the program gives one to the managers of all
// its sign-ins (Manager.UseDisk), so that many sign-ins together cannot fill
// the disk that each alone could not. A file's bytes are taken as they are
// written and given back when the file is removed.
type Disk struct {
	mu    sync.Mutex
	limit int64
	used  int64
}

// NewDisk returns a bound of limit bytes.
func NewDisk(limit int64) *Disk { return &Disk{limit: limit} }

// ErrDiskFull: the files of all sign-ins together hold as much disk as the
// program allows (Limits.MaxDisk).
var ErrDiskFull = errors.New("the files of every sign-in's exports and imports together hold as much disk as the program allows; " +
	"delete a finished job, or wait until one is removed")

// take reserves n bytes, or reports that they would pass the bound.
func (d *Disk) take(n int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.used+n > d.limit {
		return false
	}
	d.used += n
	return true
}

// give returns n bytes taken before.
func (d *Disk) give(n int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.used = max(d.used-n, 0)
}

// Used reports the bytes the files hold now.
func (d *Disk) Used() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.used
}
