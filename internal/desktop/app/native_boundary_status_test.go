package app

import (
	"sync/atomic"
	"testing"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

type statusBoundaryOwnership interface{ OwnsCaller(bridge.Caller) bool }
type statusBoundaryHost struct {
	*boundaryOrdinaryHost
	calls atomic.Int32
	owns  func(bridge.Caller) bool
}

func (h *statusBoundaryHost) OwnsCaller(caller bridge.Caller) bool {
	h.calls.Add(1)
	return h.owns(caller)
}
func requireStatusBoundaryOwnership(t *testing.T, boundary *nativeBoundary) statusBoundaryOwnership {
	t.Helper()
	owner, ok := any(boundary).(statusBoundaryOwnership)
	if !ok {
		t.Fatal("actual nativeBoundary lacks optional nonblocking status ownership forwarding")
	}
	return owner
}

func TestStatusNativeBoundaryForwardsOriginalCallerWithoutNativeFallback(t *testing.T) {
	caller := originalBoundaryCaller(t)
	host := &statusBoundaryHost{boundaryOrdinaryHost: &boundaryOrdinaryHost{}, owns: func(actual bridge.Caller) bool { return actual.SameNativeDocument(caller) && actual.Valid() }}
	owner := requireStatusBoundaryOwnership(t, &nativeBoundary{host: host})
	if !owner.OwnsCaller(caller) {
		t.Fatal("actual boundary did not forward original native caller")
	}
	if owner.OwnsCaller(bridge.Caller{}) {
		t.Fatal("boundary manufactured authority for missing caller")
	}
	if host.calls.Load() != 2 || host.boundaryOrdinaryHost.calls.Load() != 0 {
		t.Fatal("ownership read used a native callback fallback")
	}
}

func TestStatusNativeBoundaryMissingUnsupportedAndTypedNilHostsRefuseOwnership(t *testing.T) {
	caller := originalBoundaryCaller(t)
	ordinary := &boundaryOrdinaryHost{}
	var typedNil *nativebridge.Host
	for _, boundary := range []*nativeBoundary{{}, {host: ordinary}, {host: typedNil}} {
		if requireStatusBoundaryOwnership(t, boundary).OwnsCaller(caller) {
			t.Fatal("missing ownership capability treated as native status authority")
		}
	}
	if ordinary.calls.Load() != 0 {
		t.Fatal("unsupported read used ordinary native caller fallback")
	}
}
