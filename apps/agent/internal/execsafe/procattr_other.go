//go:build !linux

package execsafe

import "os/exec"

func setProcAttrs(*exec.Cmd) {}
