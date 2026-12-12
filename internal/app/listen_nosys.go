//go:build !windows && !unix

package app

// On a system that is neither Windows nor Unix the program does not start (see
// datadir_other.go); these only let it build.

func addrTaken(error) bool  { return false }
func addrAbsent(error) bool { return false }
