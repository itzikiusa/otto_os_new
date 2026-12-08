//go:build darwin || linux

package reservedendpoint

import (
	"bufio"
	"net"
	"testing"
	"time"
)

type metadataOnlyEndpointWrapper struct{ net.Listener }

func TestValidateListenerRetainsOriginalQueuedConnection(t *testing.T) {
	requireEndpointOS(t)
	listener := originalListener(t, "127.0.0.1:0")
	origin := "http://" + listener.Addr().String()
	conn := queuedConnection(t, listener.Addr().String(), "validator-must-not-accept")
	if err := ValidateListener(listener, origin); err != nil {
		t.Fatal(err)
	}
	// An observer must not listen/accept, duplicate/rebind, or consume the queue.
	_ = listener.SetDeadline(time.Now().Add(2 * time.Second))
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal("validation consumed original accept queue", err)
	}
	defer accepted.Close()
	_ = accepted.SetDeadline(time.Now().Add(2 * time.Second))
	line, err := bufio.NewReader(accepted).ReadString('\n')
	if err != nil || line != "validator-must-not-accept\n" {
		t.Fatal("original queue changed", line, err)
	}
	_ = conn.Close()
}
func TestValidateListenerRejectsMetadataOnlyWrapperAndMismatchedOrigin(t *testing.T) {
	requireEndpointOS(t)
	listener := originalListener(t, "127.0.0.1:0")
	origin := "http://" + listener.Addr().String()
	var typedNil *net.TCPListener
	for _, value := range []net.Listener{nil, typedNil, metadataOnlyEndpointWrapper{listener}} {
		if err := ValidateListener(value, origin); err == nil {
			t.Fatal("non-original TCP listener accepted", value)
		}
	}
	if err := ValidateListener(listener, origin+"/"); err == nil {
		t.Fatal("different origin representation accepted")
	}
	if err := ValidateListener(listener, "http://127.0.0.1:0"); err == nil {
		t.Fatal("unbound origin accepted")
	}
}
func TestValidateListenerRejectsClosedAndWildcardOriginalSockets(t *testing.T) {
	requireEndpointOS(t)
	listener := originalListener(t, "127.0.0.1:0")
	origin := "http://" + listener.Addr().String()
	_ = listener.Close()
	if err := ValidateListener(listener, origin); err == nil {
		t.Fatal("closed original socket acquired validation")
	}
	wildcard := originalListener(t, "0.0.0.0:0")
	if err := ValidateListener(wildcard, "http://"+wildcard.Addr().String()); err == nil {
		t.Fatal("wildcard listener accepted")
	}
}
