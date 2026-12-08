//go:build !darwin && !linux

package httphead

import "net"

const supportsIdleReuse = false

func idleSocketClean(net.Conn) bool {
	return false
}
