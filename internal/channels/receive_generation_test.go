package channels

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
)

func TestReceiveGenerationRetirementCancelsBeforeJoining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		generation := newReceiveGeneration(context.Background())
		if generation.ctx.Err() != nil {
			t.Fatal("listener context ended before retirement")
		}
		cancelled, release, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		releaseListener := func() { releaseOnce.Do(func() { close(release) }) }
		defer func() { releaseListener(); generation.retire() }()
		generation.listeners.Add(1)
		go func() {
			defer generation.listeners.Done()
			<-generation.ctx.Done()
			close(cancelled)
			<-release
		}()
		go func() { generation.retire(); close(joined) }()
		synctest.Wait()
		select {
		case <-cancelled:
		default:
			t.Fatal("retirement did not cancel listener first")
		}
		select {
		case <-joined:
			t.Fatal("retirement returned with listener still using its generation")
		default:
		}
		releaseListener()
		synctest.Wait()
		select {
		case <-joined:
		default:
			t.Fatal("retirement did not join released listener")
		}
		generation.retire()
	})
}

func TestReceiveGenerationStaleRetirementCannotCancelReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		defer cancel()
		stale := newReceiveGeneration(parent)
		stale.retire()
		current := newReceiveGeneration(parent)
		defer func() { cancel(); current.retire() }()
		if stale.ctx.Err() != context.Canceled {
			t.Fatal("previous generation not retired")
		}
		stale.retire()
		if current.ctx.Err() != nil {
			t.Fatal("stale retirement cancelled replacement listener")
		}
		done := make(chan struct{})
		current.listeners.Add(1)
		go func() { defer current.listeners.Done(); <-current.ctx.Done(); close(done) }()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("replacement listener ended before parent shutdown")
		default:
		}
		cancel()
		current.retire()
		select {
		case <-done:
		default:
			t.Fatal("parent shutdown did not join replacement listener")
		}
		if current.ctx.Err() != context.Canceled {
			t.Fatal("shutdown left replacement context usable")
		}
	})
}
