//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package app

// lockDataDir does not hold the data directory on a system that is neither
// Windows nor one with flock(2): two programs started there on the same
// directory are not kept apart.
func lockDataDir(string) (closer, error) { return noLock{}, nil }

type noLock struct{}

func (noLock) Close() error { return nil }
