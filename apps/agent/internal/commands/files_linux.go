//go:build linux

package commands

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// The main goroutine keeps the process's main thread to itself. Go parks a
// locked main thread instead of ending it when its goroutine exits, so a
// file operation that ran there would leave it switched to the account
// user; /proc/<pid>/status also reports that thread.
func init() { runtime.LockOSThread() }

// asUser runs fn on a fresh OS thread that has become the account user for
// file access:
//
//   - setgroups, setfsgid and setfsuid change only the calling thread (the
//     raw system calls, not the libc or Go wrappers that change every
//     thread), so the rest of the agent keeps running as root;
//   - capset then drops every capability of that thread, so the kernel
//     checks permissions exactly as it would for the account's own process;
//   - the goroutine never unlocks the thread, so Go terminates the thread
//     when fn returns instead of reusing it for other goroutines.
func (linuxHost) asUser(uid, gid uint32, fn func() error) error {
	if uid == 0 || gid == 0 {
		return errInvalidAccount
	}
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		// No UnlockOSThread: the thread exits with this goroutine.
		defer func() {
			if p := recover(); p != nil {
				done <- fmt.Errorf("file operation panicked: %v", p)
			}
		}()
		if err := becomeUser(uid, gid); err != nil {
			done <- err
			return
		}
		done <- fn()
	}()
	return <-done
}

func becomeUser(uid, gid uint32) error {
	if unix.Gettid() == unix.Getpid() {
		return errors.New("file operation on the main thread")
	}
	if err := unix.Setgroups([]int{int(gid)}); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	_, _ = unix.SetfsgidRetGid(int(gid)) // checked below: setfsgid reports no errors
	if cur, _ := unix.SetfsgidRetGid(-1); cur != int(gid) {
		return errors.New("setfsgid did not take effect")
	}
	_, _ = unix.SetfsuidRetUid(int(uid)) // checked below
	if cur, _ := unix.SetfsuidRetUid(-1); cur != int(uid) {
		return errors.New("setfsuid did not take effect")
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("capset: %w", err)
	}
	return nil
}

// openHome opens home as an os.Root after checking that it is a real
// directory (not a symlink) owned by uid, and that the directory opened is
// the one checked.
func (linuxHost) openHome(home string, uid uint32) (*os.Root, error) {
	lfi, err := os.Lstat(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errMissing
	}
	if err != nil {
		return nil, err
	}
	lst, ok := lfi.Sys().(*syscall.Stat_t)
	if !ok || !lfi.IsDir() || lst.Uid != uid {
		return nil, errMissing
	}
	r, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	fi, err := r.Stat(".")
	if err != nil {
		_ = r.Close()
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Dev != lst.Dev || st.Ino != lst.Ino {
		_ = r.Close()
		return nil, errMissing
	}
	return r, nil
}

// errnoCode maps system errors to stable codes; nil when there is none.
func errnoCode(err error) error {
	var errno unix.Errno
	if !errors.As(err, &errno) {
		return nil
	}
	switch errno {
	case unix.ENOENT:
		return errPathNotFound
	case unix.EEXIST, unix.ENOTEMPTY:
		return errPathExists
	case unix.ENOTDIR:
		return errNotDir
	case unix.EISDIR:
		return errNotFile
	case unix.EACCES, unix.EPERM, unix.EROFS:
		return errPermission
	case unix.ENOSPC, unix.EDQUOT:
		return errDiskFull
	case unix.EFBIG:
		return errTooLarge
	case unix.ELOOP, unix.ENAMETOOLONG, unix.EXDEV, unix.EINVAL:
		return errInvalidPath
	}
	return nil
}
