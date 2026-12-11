//go:build linux

package commands

import (
	"encoding/binary"
	"unsafe"

	"golang.org/x/sys/unix"
)

// User quotas through quotactl_fd(2) (Linux 5.14), which names the file
// system by an open directory: no device path, no /etc/fstab, no setquota.
// The generic Q_SETQUOTA works for ext4 and XFS alike.
const (
	qSetQuota   = 0x800008 // Q_SETQUOTA
	qXGetQStat  = 0x5805   // Q_XGETQSTAT, which every quota file system answers
	userQuota   = 0        // USRQUOTA
	qifBLimits  = 1        // dqblk.valid: the block limits are set
	udqEnforced = 1 << 1   // FS_QUOTA_UDQ_ENFD: user limits are enforced
)

// dqblk is struct if_dqblk. The block limits count 1 KiB blocks.
type dqblk struct {
	bhardlimit, bsoftlimit, curspace uint64
	ihardlimit, isoftlimit, curinode uint64
	btime, itime                     uint64
	valid                            uint32
	_                                uint32
}

func quotactlFd(fd, cmd int, id uint32, addr unsafe.Pointer) error {
	_, _, errno := unix.Syscall6(unix.SYS_QUOTACTL_FD, uintptr(fd), uintptr(cmd<<8|userQuota), uintptr(id), uintptr(addr), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func (linuxHost) diskQuotaOn(root string) bool {
	fd, err := openRoot(root, false)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	// struct fs_quota_stat is 80 bytes; its flags are a uint16 at offset 2.
	var buf [128]byte
	if err := quotactlFd(fd, qXGetQStat, 0, unsafe.Pointer(&buf)); err != nil { //nolint:gosec // G103: the kernel fills the buffer
		return false
	}
	return binary.NativeEndian.Uint16(buf[2:])&udqEnforced != 0
}

func (linuxHost) setDiskLimit(root string, uid uint32, mb uint64) error {
	fd, err := openRoot(root, false)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	q := dqblk{bhardlimit: mb << 10, bsoftlimit: mb << 10, valid: qifBLimits}
	return quotactlFd(fd, qSetQuota, uid, unsafe.Pointer(&q)) //nolint:gosec // G103: the kernel reads the struct
}
