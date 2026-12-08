//go:build darwin || linux

package insights

import "golang.org/x/sys/unix"

// Called only by the coordinator-owned helper child, before its readiness output.
func privateRawTerminal(fd int) (func(), error) {
	saved, e := unix.IoctlGetTermios(fd, privateGetTermios)
	if e != nil {
		return nil, e
	}
	raw := *saved
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if e = unix.IoctlSetTermios(fd, privateSetTermios, &raw); e != nil {
		return nil, e
	}
	return func() { _ = unix.IoctlSetTermios(fd, privateSetTermios, saved) }, nil
}
