//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package app

// listenControlFD sets nothing on a system without SO_REUSEPORT.
func listenControlFD(uintptr) error { return nil }
