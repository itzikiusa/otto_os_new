//go:build linux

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
	var pid int32
	var uid uint32
	var queryErr error
	err = raw.Control(func(fd uintptr) {
		cred, e := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if e != nil {
			queryErr = e
			return
		}
		pid, uid = cred.Pid, cred.Uid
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
	return s.Ctim.Sec, s.Ctim.Nsec
}
