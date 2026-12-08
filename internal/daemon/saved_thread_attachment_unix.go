//go:build darwin || linux

package daemon

import (
	"os"

	"golang.org/x/sys/unix"
)

func openSavedThreadAttachment(profile, threadID, attachmentID string) (*os.File, error) {
	const directory = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC
	root, err := unix.Open(profile, directory|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	attachments, err := unix.Openat(root, "runtime-attachments", directory|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(attachments)
	thread, err := unix.Openat(attachments, threadID, directory|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(thread)
	fd, err := unix.Openat(thread, attachmentID, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
		unix.Close(fd)
		return nil, os.ErrNotExist
	}
	return os.NewFile(uintptr(fd), attachmentID), nil
}
