//go:build linux

package execsafe

import (
	"os/exec"
	"syscall"
)

// setProcAttrs puts the child in its own process group, so terminal signals
// aimed at the agent's group do not reach it half-way through a change.
// (Pdeathsig is deliberately not used: in Go it fires when the creating OS
// thread exits, which can kill a healthy child.)
func setProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
