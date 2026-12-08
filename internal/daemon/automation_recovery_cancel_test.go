package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Reproduce the ordering in which the scheduled child's cancellation reaches
// its DB waiter before withStartup's asynchronous AfterFunc cancels the request.
// A canceled host must not consume the sweep as a nonfatal SQL warning.
func TestAutomationHostScheduledRecoveryChecksOwnerBeforeConsumingWarning(t *testing.T) {
	f := newAutomationHostFixture(t)
	automationRecoveryRows(t, f)
	pool := f.base.store.Writer
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := pool.Stats().WaitCount
	// Internal recovery is always serialized by startup in production. Keep its
	// request context live here to deterministically model the not-yet-run host
	// AfterFunc, rather than depending on which cancellation callback wins.
	f.runtime.startup.Lock()
	defer f.runtime.startup.Unlock()
	done := make(chan error, 1)
	go func() { done <- f.runtime.recoverScheduled(context.Background()) }()
	until := time.Now().Add(time.Second)
	for pool.Stats().WaitCount == before && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if pool.Stats().WaitCount == before {
		conn.Close()
		<-done
		t.Fatal("recovery did not reach the selected writer pool")
	}
	f.runtime.cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("host cancellation was consumed as a recovery warning: %v", err)
		}
	case <-time.After(time.Second):
		conn.Close()
		<-done
		t.Fatal("canceled child DB recovery did not join")
	}
	if f.runtime.scheduledRecovered {
		t.Fatal("canceled sweep marked recovered")
	}
	if f.runtime.started || f.runtime.supervisor != nil {
		t.Fatal("recovery activated producers")
	}
}
