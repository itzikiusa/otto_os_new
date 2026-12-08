package app

import (
	"context"
	"errors"
	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/profilestore"
	"testing"
)

func TestSelectedJoinedStartupDiagnosticDoesNotRetainRetiredNativeProfile(t *testing.T) {
	root := t.TempDir()
	profile, err := profilestore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer profile.Close()
	selected := &ContinuityBoot{Profile: profile}
	entry, lease, outer, err := enterContinuityProfile(context.Background(), selected)
	if err != nil {
		t.Fatal(err)
	}
	lease.started.Store(true)
	request, _, start, _ := selectedChildFixture(t)
	refused := errors.New("synthetic actual startup authentication refusal")
	child := newSelectedChildOwner(entry, request, start, func(context.Context, ownedchild.Ready) error { return refused })
	if err := child.Start(entry); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	close(closed)
	ctx, cancel := context.WithCancel(entry)
	runtime := &selectedOwnedRuntime{ctx: ctx, cancel: cancel, boot: SelectedOwnedBoot{Profile: profile}, child: child, started: true, startupDone: closed, watchDone: closed}
	called := false
	result := (nativeRunCapabilities{selected: runtime}).closeBeforeNative(context.Background(), func() error { called = true; return nil })
	if !called || !runtime.ShutdownComplete() || !errors.Is(result, refused) {
		t.Fatal("cleanup lost actual join or startup diagnostic", result)
	}
	if !lease.retired.Load() {
		lease.retired.Store(true)
		_ = finishContinuityProfile(lease, outer, result)
		t.Fatal("joined startup diagnostic treated as unproved native retirement despite actual cleanup success")
	}
	if next, err := profilestore.Open(root); err == nil {
		next.Close()
		t.Fatal("native cleanup released outer profile before application return")
	}
	result = finishContinuityProfile(lease, outer, result)
	if !errors.Is(result, refused) {
		t.Fatal("outer return erased startup diagnostic", result)
	}
	next, err := profilestore.Open(root)
	if err != nil {
		t.Fatal("positively joined profile remained locked", err)
	}
	defer next.Close()
}
func TestSelectedNativeCleanupFailureStillRetainsOriginalProfileFence(t *testing.T) {
	root := t.TempDir()
	profile, err := profilestore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer profile.Close()
	entry, lease, outer, err := enterContinuityProfile(context.Background(), &ContinuityBoot{Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	lease.started.Store(true)
	closed := make(chan struct{})
	close(closed)
	ctx, cancel := context.WithCancel(entry)
	runtime := &selectedOwnedRuntime{ctx: ctx, cancel: cancel, started: true, startupDone: closed, watchDone: closed}
	failed := errors.New("synthetic actual native cleanup not proved")
	result := (nativeRunCapabilities{selected: runtime}).closeBeforeNative(context.Background(), func() error { return failed })
	if !errors.Is(result, failed) || lease.retired.Load() {
		t.Fatal("native failure claimed retirement", result)
	}
	if finishContinuityProfile(lease, outer, result) == nil {
		t.Fatal("unproved native failure released outer lease")
	}
	if next, err := profilestore.Open(root); err == nil {
		next.Close()
		t.Fatal("unproved native cleanup released actual profile flock")
	}
	// This fixture owns no native object; reclaim only its own synthetic fence.
	lease.retired.Store(true)
	_ = lease.release()
}
