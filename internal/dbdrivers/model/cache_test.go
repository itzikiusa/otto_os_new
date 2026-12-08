package model

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/core"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResourceCacheIndependentKeysAndSingleFlight(t *testing.T) {
	c := NewResourceCache[int](nil)
	c.InsertReady("warm", 2)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := c.GetOrTryInit(context.Background(), "blocked", nil, func(int) bool { return true }, func(ctx context.Context) (int, error) {
			close(entered)
			select {
			case <-release:
				return 1, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
		done <- e
	}()
	<-entered
	v, e := c.GetOrTryInit(context.Background(), "warm", nil, func(int) bool { return true }, func(context.Context) (int, error) { t.Error("warm initialized twice"); return 0, nil })
	if e != nil || v != 2 {
		t.Fatal(v, e)
	}
	close(release)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := c.GetOrTryInit(context.Background(), "shared", nil, func(int) bool { return true }, func(context.Context) (int, error) { calls.Add(1); return 7, nil })
			if e != nil || v != 7 {
				t.Error(v, e)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}
func TestResourceCacheRetireInitializerAndFreshGeneration(t *testing.T) {
	var discarded atomic.Int32
	c := NewResourceCache[int](func(int) { discarded.Add(1) })
	entered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := c.GetOrTryInit(context.Background(), "key", nil, func(int) bool { return true }, func(ctx context.Context) (int, error) { close(entered); <-ctx.Done(); return 1, nil })
		done <- e
	}()
	<-entered
	if _, ok := c.Remove("key"); ok {
		t.Fatal("pending became ready")
	}
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("retired setup published")
		}
	case <-time.After(time.Second):
		t.Fatal("retirement not delivered")
	}
	if _, ok := c.GetReady("key"); ok || discarded.Load() != 1 {
		t.Fatal("late resource retained", discarded.Load())
	}
	c.InsertReady("key", 2)
	old, ok := c.Remove("key")
	c.InsertReady("key", 3)
	fresh, ready := c.GetReady("key")
	if !ok || old != 2 || !ready || fresh != 3 {
		t.Fatal(old, fresh)
	}
}
func TestResourceCacheCancelledFailedKeysAndIdleOwnership(t *testing.T) {
	var c ResourceCache[int]
	life := NewLifecycle()
	life.Retire()
	if _, e := c.GetOrTryInit(context.Background(), "retired", life, func(int) bool { return true }, func(context.Context) (int, error) { t.Fatal("retired caller initialized"); return 0, nil }); e == nil {
		t.Fatal("retirement ignored")
	}
	for i := 0; i < 100; i++ {
		_, e := c.GetOrTryInit(context.Background(), string(rune(i)), nil, func(int) bool { return true }, func(context.Context) (int, error) { return 0, errors.New("fixture") })
		if e == nil {
			t.Fatal("failed setup accepted")
		}
	}
	if c.Len() != 0 {
		t.Fatal("failed keys leaked", c.Len())
	}
	c.InsertReady("old", 4)
	time.Sleep(3 * time.Millisecond)
	if entries := c.TakeIdle(time.Millisecond); len(entries) != 1 || entries[0].Key != "old" || entries[0].Value != 4 || c.Len() != 0 {
		t.Fatal(entries)
	}
	c.InsertReady("scope|1", 1)
	c.InsertReady("scope|2", 2)
	c.InsertReady("other", 3)
	if got := c.RemoveWhere(func(k string) bool { return len(k) > 6 && k[:6] == "scope|" }); len(got) != 2 {
		t.Fatal(got)
	}
	if c.Len() != 1 {
		t.Fatal(c.Len())
	}
}

func TestResourceCacheRetirementWinsCooperativeInitializerError(t *testing.T) {
	for _, slotRetired := range []bool{false, true} {
		t.Run(fmt.Sprint(slotRetired), func(t *testing.T) {
			c := NewResourceCache[int](nil)
			life := NewLifecycle()
			entered := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				_, e := c.GetOrTryInit(context.Background(), "x", life, nil, func(ctx context.Context) (int, error) { close(entered); <-ctx.Done(); return 0, ctx.Err() })
				done <- e
			}()
			<-entered
			if slotRetired {
				c.Remove("x")
			} else {
				life.Retire()
			}
			select {
			case e := <-done:
				var ce core.Error
				if !errors.As(e, &ce) || ce.Kind != core.Conflict || ce.Detail != "Connection closed; retry to reconnect" {
					t.Fatalf("retirement precedence lost: %T %v", e, e)
				}
			case <-time.After(time.Second):
				t.Fatal("factory cancellation not observed")
			}
		})
	}
}
