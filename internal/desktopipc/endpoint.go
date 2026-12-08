//go:build darwin || linux

package desktopipc

import (
	"errors"
	"golang.org/x/sys/unix"
	"net"
	"os"
	"strings"
	"syscall"
	"time"
)

type endpoint struct {
	path                string
	uid                 uint32
	dir, lock           *os.File
	dirInfo, socketInfo os.FileInfo
	listener            *net.UnixListener
}

func parentOf(path string) string {
	at := strings.LastIndexByte(path, '/')
	if at == 0 {
		return "/"
	}
	if at > 0 {
		return path[:at]
	}
	return "."
}
func owner(info os.FileInfo) uint32 { return info.Sys().(*syscall.Stat_t).Uid }
func privateDirectory(path string, uid uint32, create bool) (*os.File, os.FileInfo, error) {
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return nil, nil, err
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || owner(info) != uid {
		_ = f.Close()
		return nil, nil, ErrUnauthorized
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(info, current) {
		_ = f.Close()
		return nil, nil, ErrUnauthorized
	}
	return f, info, nil
}
func socketInfo(path string, uid uint32) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 || owner(info) != uid {
		return nil, ErrUnauthorized
	}
	return info, nil
}
func listenEndpoint(path string, uid uint32) (e *endpoint, err error) {
	e = &endpoint{path: path, uid: uid}
	e.dir, e.dirInfo, err = privateDirectory(parentOf(path), uid, true)
	if err != nil {
		return nil, err
	}
	allocated := e
	defer func() {
		if err != nil {
			_ = allocated.close()
		}
	}()
	lockPath := parentOf(path) + "/.desktop-ipc.lock"
	e.lock, err = os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	st, err := e.lock.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || owner(st) != uid {
		return nil, ErrUnauthorized
	}
	if err = unix.Flock(int(e.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, ErrInUse
	}
	if previous, statErr := os.Lstat(path); statErr == nil {
		if _, err = socketInfo(path, uid); err != nil {
			return nil, err
		}
		c, dialErr := net.DialTimeout("unix", path, 100*time.Millisecond)
		if dialErr == nil {
			_ = c.Close()
			return nil, ErrInUse
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, dialErr
		}
		current, statErr := os.Lstat(path)
		if statErr != nil || !os.SameFile(previous, current) {
			return nil, ErrUnauthorized
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(statErr) {
		return nil, statErr
	}
	current, err := os.Stat(parentOf(path))
	if err != nil || !os.SameFile(e.dirInfo, current) {
		return nil, ErrUnauthorized
	}
	e.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	e.listener.SetUnlinkOnClose(false)
	if err = os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	e.socketInfo, err = socketInfo(path, uid)
	if err != nil {
		return nil, err
	}
	return e, nil
}
func (e *endpoint) close() error {
	if e == nil {
		return nil
	}
	var result error
	if e.listener != nil {
		_ = e.listener.Close()
	}
	if e.socketInfo != nil {
		current, err := os.Lstat(e.path)
		if err == nil && os.SameFile(e.socketInfo, current) {
			result = os.Remove(e.path)
		} else if err != nil && !os.IsNotExist(err) {
			result = err
		} else if err == nil {
			result = ErrUnauthorized
		}
	}
	if e.lock != nil {
		_ = unix.Flock(int(e.lock.Fd()), unix.LOCK_UN)
		result = errors.Join(result, e.lock.Close())
	}
	if e.dir != nil {
		result = errors.Join(result, e.dir.Close())
	}
	return result
}
