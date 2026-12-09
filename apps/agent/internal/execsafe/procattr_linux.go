//go:build linux

package execsafe

import (
	"os/exec"
	"syscall"
)

// setProcAttrs puts the child in its own process group, so terminal signals
// aimed at the agent's group do not reach it half-way through a change.
// (Pdeathsig is deliberately not used: in Go it fires when the creating OS
// thread exits, which can kill a healthy child.) A non-zero uid runs the
// child as that user, with gid as its only group.
func setProcAttrs(cmd *exec.Cmd, uid, gid uint32) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if uid != 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uid, Gid: gid, Groups: []uint32{gid}}
	}
	return nil
}
