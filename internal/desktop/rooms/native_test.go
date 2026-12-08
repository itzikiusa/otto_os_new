package rooms

import (
	"errors"
	"otto/internal/desktop/bridge"
	"testing"
)

func TestNativeRoomBackendRequiresOwnedFactoryAndCallerResolver(t *testing.T) {
	if backend, err := NewNative(nil, nil); backend != nil || !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("unbound native room backend %v %v", backend, err)
	}
}
