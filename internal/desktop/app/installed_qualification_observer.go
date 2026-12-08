//go:build darwin && cgo && otto_installed_qualification

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
void otto_installed_qualification_start(void *, void *);
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"otto/internal/desktop/nativebridge"
)

var installedObservation struct {
	sync.Mutex
	lifecycle *InstalledLifecycle
}
var installedObservationFailures atomic.Int32
var installedObservationStarted atomic.Bool

// Tag-only observation of the actual lifecycle. It cannot issue a receipt,
// admit a peer, replace its Inspector or select a caller/window/process.
func BindInstalledQualification(l *InstalledLifecycle) error {
	installedObservation.Lock()
	defer installedObservation.Unlock()
	if l == nil || l.peer == nil || installedObservation.lifecycle != nil {
		return errors.New("qualification requires one actual installed peer lifecycle")
	}
	installedObservation.lifecycle = l
	return nil
}

//export ottoInstalledQualificationCheck
func ottoInstalledQualificationCheck(passed C.int) {
	if passed == 0 {
		installedObservationFailures.Add(1)
	}
}

//export ottoInstalledQualificationPeerReady
func ottoInstalledQualificationPeerReady() C.int {
	installedObservation.Lock()
	l := installedObservation.lifecycle
	installedObservation.Unlock()
	if l == nil || l.peer == nil {
		return 0
	}
	p := l.peer
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.connected && p.lastErr == nil && !p.closed && p.ctx.Err() == nil {
		return 1
	}
	return 0
}

//export ottoInstalledQualificationReadiness
func ottoInstalledQualificationReadiness() C.uint {
	installedObservation.Lock()
	l := installedObservation.lifecycle
	installedObservation.Unlock()
	if l == nil {
		return 0
	}
	var flags uint32
	l.mu.Lock()
	if l.started {
		flags |= 1
	}
	p := l.peer
	startupDone := l.startupDone
	l.mu.Unlock()
	select {
	case <-startupDone:
		flags |= 2
	default:
	}
	if p == nil {
		return C.uint(flags)
	}
	p.mu.Lock()
	if p.started {
		flags |= 4
	}
	if p.connected && p.lastErr == nil && !p.closed && p.ctx.Err() == nil {
		flags |= 16
	}
	ready := p.ready
	p.mu.Unlock()
	select {
	case <-ready:
		flags |= 8
	default:
	}
	return C.uint(flags)
}

func observeNativeReady(view nativebridge.NativeView) {
	if installedObservationStarted.CompareAndSwap(false, true) {
		C.otto_installed_qualification_start(view.Window, view.WebView)
	}
}
func observeNativeSecondary(string, nativebridge.NativeView) {}
func observeWindowRegistryBeforeRestore(string)              {}
func observeDaemonJoined(string, error) error {
	return errors.New("installed qualification must never use the development-owned daemon path")
}

func InstalledQualificationResult() error {
	installedObservation.Lock()
	l := installedObservation.lifecycle
	installedObservation.Unlock()
	joined := l != nil && l.ShutdownComplete() && l.peer != nil
	if joined {
		select {
		case <-l.peer.done:
		default:
			joined = false
		}
	}
	if !installedObservationStarted.Load() || !joined {
		fmt.Println("FAIL installed-owned-native-peer-joined")
		installedObservationFailures.Add(1)
	} else {
		fmt.Println("PASS installed-owned-native-peer-joined")
	}
	if installedObservationFailures.Load() != 0 {
		return errors.New("instrumented installed qualification assertions failed")
	}
	return nil
}
