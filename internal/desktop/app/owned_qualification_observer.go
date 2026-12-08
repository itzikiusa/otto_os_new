//go:build darwin && cgo && otto_owned_qualification

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
void otto_owned_qualification_start(void *, void *);
*/
import "C"
import (
	"errors"
	"fmt"
	"otto/internal/desktop/nativebridge"
	"otto/internal/processidentity"
	"sync"
	"sync/atomic"
)

var ownedObservation struct {
	sync.Mutex
	peer     *installedPeerLifetime
	expected processidentity.Basic
}
var ownedObservationFailures atomic.Int32
var ownedObservationStarted, ownedObservationConnected atomic.Bool

func observeOwnedNativePeer(peer *installedPeerLifetime, expected processidentity.Basic) {
	ownedObservation.Lock()
	defer ownedObservation.Unlock()
	if peer == nil || expected.PID == 0 || ownedObservation.peer != nil {
		ownedObservationFailures.Add(1)
		return
	}
	ownedObservation.peer = peer
	ownedObservation.expected = ownedExpected(expected)
}

//export ottoOwnedQualificationCheck
func ottoOwnedQualificationCheck(passed C.int) {
	if passed == 0 {
		ownedObservationFailures.Add(1)
	}
}

//export ottoOwnedQualificationPeerReady
func ottoOwnedQualificationPeerReady() C.int {
	ownedObservation.Lock()
	p := ownedObservation.peer
	expected := ownedObservation.expected
	ownedObservation.Unlock()
	if p == nil || expected.PID == 0 {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.connected && p.lastErr == nil && !p.closed && p.ctx.Err() == nil {
		ownedObservationConnected.Store(true)
		return 1
	}
	return 0
}

//export ottoOwnedQualificationFlags
func ottoOwnedQualificationFlags() C.uint {
	ownedObservation.Lock()
	p := ownedObservation.peer
	ownedObservation.Unlock()
	if p == nil {
		return 0
	}
	p.mu.Lock()
	var bits uint32 = 1
	if p.started {
		bits |= 2
	}
	if p.connected {
		bits |= 8
	}
	if p.closed {
		bits |= 16
	}
	if p.lastErr != nil {
		bits |= 32
	}
	if p.ctx.Err() != nil {
		bits |= 64
	}
	ready := p.ready
	p.mu.Unlock()
	select {
	case <-ready:
		bits |= 4
	default:
	}
	return C.uint(bits)
}

func observeNativeReady(v nativebridge.NativeView) {
	if ownedObservationStarted.CompareAndSwap(false, true) {
		C.otto_owned_qualification_start(v.Window, v.WebView)
	}
}
func observeNativeSecondary(string, nativebridge.NativeView) {}
func observeWindowRegistryBeforeRestore(string)              {}
func observeDaemonJoined(string, error) error {
	return errors.New("owned external qualification cannot use in-process diagnostic Run")
}

// OwnedQualificationResult is called only AFTER ownedchild.Run's actual sole
// Wait returned. It cannot manufacture native capture/admission or issue a PID.
func OwnedQualificationResult(childResult error) error {
	ownedObservation.Lock()
	p := ownedObservation.peer
	ownedObservation.Unlock()
	joined := p != nil && p.ShutdownComplete()
	pass := childResult == nil && joined && ownedObservationStarted.Load() && ownedObservationConnected.Load()
	if pass {
		fmt.Println("PASS owned-real-native-peer-and-original-child-Wait-joined")
	} else {
		fmt.Println("FAIL owned-real-native-peer-and-original-child-Wait-joined")
		ownedObservationFailures.Add(1)
	}
	if ownedObservationFailures.Load() != 0 {
		return errors.Join(childResult, errors.New("owned native qualification failed"))
	}
	return childResult
}
