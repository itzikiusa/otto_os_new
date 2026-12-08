//go:build darwin && !cgo

package sourcetemp

import (
	"errors"
	"testing"
)

func TestDarwinMissingTMPDIRRefusesUnavailableNativeFallback(t *testing.T) {
	if _, e := CaptureFromTMPDIR(nil); !errors.Is(e, ErrNativeUnavailable) {
		t.Fatal(e)
	}
}
