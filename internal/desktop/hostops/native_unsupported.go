//go:build !darwin || !cgo

package hostops

import "otto/internal/desktop/bridge"

func NewNativeBackend(NativeCallerResolver) (Backend, error) { return nil, bridge.ErrUnavailable }
