package format

import (
	"fmt"
	"time"
)

func PoolBusyMessage(maxConnections uint32, acquireTimeout time.Duration) string {
	return fmt.Sprintf("connection busy: all %d sessions to this server are in use (waited %ds); stop a running query or retry", maxConnections, uint64(max(0, acquireTimeout)/time.Second))
}
