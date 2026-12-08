package supervisor

import (
	"context"
	"errors"
	"otto/internal/ownedcommand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPluginExitNotificationIdleAndRetireDeadlineRetainOriginal(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var starts, probes, waits atomic.Int32
	var exited atomic.Bool
	notice := ownedcommand.NewExitNotification(func() error { starts.Add(1); <-release; return nil })
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &execChild{life: life, cancel: cancel, gate: make(chan struct{}, 1), notification: notice, observe: func() (bool, error) { probes.Add(1); return exited.Load(), nil }, quiet: func() (bool, error) { return exited.Load(), nil }, retire: func() error { exited.Store(true); return nil }, soleWait: func() error { waits.Add(1); return nil }}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	time.Sleep(40 * time.Millisecond)
	if probes.Load() != 0 {
		t.Error("idle plugin owner polled", probes.Load())
	}
	_ = c.Kill()
	deadline := time.Now().Add(time.Second)
	for !exited.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !exited.Load() {
		t.Fatal("cancel did not select original retirement")
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Millisecond)
	defer stop()
	var marker interface{ UnprovedChildOwnership() }
	if e := c.Retire(ctx); !errors.As(e, &marker) {
		t.Fatal("retire deadline claimed cleanup", e)
	}
	if c.notification != notice || waits.Load() != 0 {
		t.Fatal("retire deadline dropped/reaped original watcher")
	}
	once.Do(func() { close(release) })
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := c.Retire(context.Background()); e != nil {
		t.Fatal(e)
	}
	if starts.Load() != 1 || waits.Load() != 1 {
		t.Fatal("plugin original observer/reaper duplicated", starts.Load(), waits.Load())
	}
}
