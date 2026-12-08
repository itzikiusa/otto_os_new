package product

import (
	"context"
	"errors"
	"otto/internal/identity"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

func TestBlenderFreshOwnershipGuardBeforeNumericSignal(t *testing.T) {
	var signals atomic.Int32
	for _, lost := range []error{syscall.ECHILD, errors.New("observer unavailable")} {
		e := blenderSignalOwned(func() error { return lost }, func() error { signals.Add(1); return nil })
		if !errors.Is(e, lost) || signals.Load() != 0 {
			t.Fatal("unproved ownership signaled", e, signals.Load())
		}
	}
	if e := blenderSignalOwned(func() error { return nil }, func() error { signals.Add(1); return nil }); e != nil || signals.Load() != 1 {
		t.Fatal(e, signals.Load())
	}
}
func TestBlenderCancelBeforeAsyncObservationNeverSignalsLostOwner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var signals, waits atomic.Int32
	observation := make(chan struct{})
	e := blenderWaitOwned(ctx, func() (bool, error) {
		select {
		case <-observation:
			return false, syscall.ECHILD
		default:
			return false, nil
		}
	}, func() error {
		return blenderSignalOwned(func() error { close(observation); return syscall.ECHILD }, func() error { signals.Add(1); return nil })
	}, func() error { waits.Add(1); return nil })
	if !errors.Is(e, syscall.ECHILD) || signals.Load() != 0 || waits.Load() != 0 {
		t.Fatal(e, signals.Load(), waits.Load())
	}
}

func TestBlenderUnprovedNativeOwnerNeverClaimsCleanClose(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	m := &blenderMock{run: func(ctx context.Context, c BlenderCommand) (BlenderOutput, error) {
		close(entered)
		<-release
		return BlenderOutput{}, blenderOwnershipError{syscall.ECHILD}
	}}
	s, story, att, _ := blenderFixture(t, m)
	if _, e := s.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, att.ID); e != nil {
		t.Fatal(e)
	}
	<-entered
	close(release)
	e := s.Close(context.Background())
	if !errors.Is(e, syscall.ECHILD) {
		t.Fatal("Close falsely claimed native cleanup joined", e)
	}
}

func TestBlenderUnprovedVersionProbeNeverClaimsCleanClose(t *testing.T) {
	m := &blenderMock{run: func(context.Context, BlenderCommand) (BlenderOutput, error) {
		return BlenderOutput{}, blenderOwnershipError{syscall.ECHILD}
	}}
	s, _, _, _ := blenderFixture(t, m)
	if status := s.Status(context.Background()); status.Installed {
		t.Fatal("unproved version reported installed")
	}
	if e := s.Close(context.Background()); !errors.Is(e, syscall.ECHILD) {
		t.Fatal("Close falsely claimed probe child joined", e)
	}
}

func TestBlenderDirectChildRetirementHasItsOwnFreshFence(t *testing.T) {
	events := []string{}
	e := blenderRetireOwned(func() error { events = append(events, "observe"); return nil }, func() error { events = append(events, "group"); return syscall.ESRCH }, func() error { events = append(events, "child"); return nil })
	if e != nil || strings.Join(events, ",") != "observe,group,observe,child" {
		t.Fatal("group disappearance must not leave direct child", e, events)
	}
	events = nil
	count := 0
	e = blenderRetireOwned(func() error {
		events = append(events, "observe")
		count++
		if count == 2 {
			return syscall.ECHILD
		}
		return nil
	}, func() error { events = append(events, "group"); return nil }, func() error { events = append(events, "child"); return nil })
	if !errors.Is(e, syscall.ECHILD) || strings.Join(events, ",") != "observe,group,observe" {
		t.Fatal("lost second fence still signaled", e, events)
	}
}
func TestBlenderFailedGroupCleanupNeverBecomesSuccess(t *testing.T) {
	child := 0
	e := blenderRetireOwned(func() error { return nil }, func() error { return syscall.EPERM }, func() error { child++; return nil })
	var unproved blenderOwnershipError
	if !errors.As(e, &unproved) || !errors.Is(e, syscall.EPERM) || child != 1 {
		t.Fatal("failed group retirement lost diagnostic or direct child", e, child)
	}
}
