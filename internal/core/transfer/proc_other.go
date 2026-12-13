//go:build !linux

package transfer

import "os/exec"

// tieToTool leaves the program as exec.CommandContext starts it on a system
// other than Linux: a stop or the time limit kills the program itself.
func tieToTool(*exec.Cmd) func() { return func() {} }
