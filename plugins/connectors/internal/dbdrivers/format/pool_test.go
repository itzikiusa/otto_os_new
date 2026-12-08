package format

import (
	"testing"
	"time"
)

func TestPoolBusyMessageSourceShape(t *testing.T) {
	if s := PoolBusyMessage(6, 10500*time.Millisecond); s != "connection busy: all 6 sessions to this server are in use (waited 10s); stop a running query or retry" {
		t.Fatal(s)
	}
}
