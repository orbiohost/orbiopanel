//go:build !linux

package execsafe

import "os/exec"

func setProcAttrs(_ *exec.Cmd, uid, _ uint32) error {
	if uid != 0 {
		return ErrBadStream // switching users needs Linux
	}
	return nil
}
