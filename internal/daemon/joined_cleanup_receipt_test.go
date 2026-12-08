package daemon

import (
	"context"
	"errors"
	"sync/atomic"
	"syscall"
	"testing"
)

func TestApplicationJoinedDiagnosticAdvancesWithoutRepeatingOwner(t *testing.T) {
	var state applicationCloseState
	var owner, borrower int
	prepare := func() []applicationCloseStep {
		return []applicationCloseStep{{"proved-native", func() error { owner++; return applicationJoinedDiagnostic{errors.Join(syscall.EIO, syscall.EBADF)} }}, {"borrower", func() error { borrower++; return nil }}}
	}
	if !state.run(func() bool { return state.closeOwners(prepare) }) || owner != 1 || borrower != 1 {
		t.Fatal(owner, borrower)
	}
	if !errors.Is(state.diagnostic(), syscall.EIO) || !errors.Is(state.diagnostic(), syscall.EBADF) {
		t.Fatal("joined cleanup diagnostic lost", state.diagnostic())
	}
	if !state.run(func() bool { t.Fatal("proved owner cleanup repeated"); return false }) {
		t.Fatal("positive receipt not memoized")
	}
}
func TestApplicationClosePlainErrorNeverInventsJoinReceipt(t *testing.T) {
	var state applicationCloseState
	borrower := false
	if state.run(func() bool {
		return state.closeOwners(func() []applicationCloseStep {
			return []applicationCloseStep{{"unproved", func() error { return syscall.EIO }}, {"borrower", func() error { borrower = true; return nil }}}
		})
	}) || borrower || state.diagnostic() != nil {
		t.Fatal("plain error acquired a positive join receipt")
	}
}
func TestApplicationProductJoinedDiagnosticReachesTerminalOuterError(t *testing.T) {
	f, _, _ := workbenchActualFixture(t)
	// Private fault injection records the same diagnostic that the real Blender
	// receipt path supplies; all runtime/publication owners and Store are real.
	f.app.product.mu.Lock()
	f.app.product.closeDiagnostic = syscall.EIO
	f.app.product.mu.Unlock()
	var assets atomic.Int32
	original := f.app.closeAssets
	f.app.closeAssets = func() {
		assets.Add(1)
		if original != nil {
			original()
		}
	}
	f.app.Close()
	if !f.app.product.ShutdownComplete() || assets.Load() != 1 || !errors.Is(f.app.closeState.diagnostic(), syscall.EIO) {
		t.Fatal("ordinary joined cleanup retained actual application borrowers", assets.Load(), f.app.closeState.diagnostic())
	}
	var store, profile atomic.Int32
	outer := &serverShutdown{closeApplication: func() bool { return f.app.closeWithIngress(f.app.closeServices) }, closeStore: func() error { store.Add(1); return f.app.closeState.diagnostic() }, closeProfile: func() error { profile.Add(1); return nil }}
	err := outer.Close(context.Background())
	if !errors.Is(err, syscall.EIO) || errors.Is(err, ErrShutdownRetained) || store.Load() != 1 || profile.Load() != 1 {
		t.Fatal("joined cleanup was hidden or retained forever", err, store.Load(), profile.Load())
	}
}

func TestApplicationJoinedDesktopDiagnosticDoesNotRetainBorrowers(t *testing.T) {
	f, _, _ := workbenchActualFixture(t)
	if f.app.desktopPeer != nil {
		if err := f.app.desktopPeer.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	close(done)
	peer := &desktopPeerRuntime{done: done, closeErr: syscall.EIO}
	peer.once.Do(func() {})
	f.app.desktopPeer = peer
	var assets atomic.Int32
	original := f.app.closeAssets
	f.app.closeAssets = func() {
		assets.Add(1)
		if original != nil {
			original()
		}
	}
	f.app.Close()
	if assets.Load() != 1 || !errors.Is(f.app.closeState.diagnostic(), syscall.EIO) {
		t.Fatal("positive installed-peer receipt was discarded", assets.Load(), f.app.closeState.diagnostic())
	}
}
