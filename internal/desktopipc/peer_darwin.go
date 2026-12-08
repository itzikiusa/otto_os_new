//go:build darwin

package desktopipc

import (
	"golang.org/x/sys/unix"
	"net"
	"os"
	"syscall"
)

func kernelPeer(c *net.UnixConn) (uint32, uint32, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	var pid int
	var uid uint32
	var queryErr error
	err = raw.Control(func(fd uintptr) {
		pid, queryErr = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		if queryErr != nil {
			return
		}
		cred, e := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if e != nil {
			queryErr = e
			return
		}
		if cred.Version != 0 {
			queryErr = ErrUnauthorized
			return
		}
		uid = cred.Uid
	})
	if err != nil {
		return 0, 0, err
	}
	if queryErr != nil {
		return 0, 0, queryErr
	}
	if pid <= 0 {
		return 0, 0, ErrUnauthorized
	}
	return uint32(pid), uid, nil
}
func changeStamp(info os.FileInfo) (int64, int64) {
	s := info.Sys().(*syscall.Stat_t)
	return s.Ctimespec.Sec, s.Ctimespec.Nsec
}
