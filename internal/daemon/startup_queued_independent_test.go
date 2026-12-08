package daemon

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func independentWaitQueuedStartup(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		b := make([]byte, 1<<20)
		n := runtime.Stack(b, true)
		stacks := strings.Split(string(b[:n]), "\n\n")
		for _, s := range stacks {
			if strings.Contains(s, "keyedlocks.(*entry).lock") && strings.Contains(s, "(*application).startBackground") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("second startup never queued on actual startup gate")
		}
		time.Sleep(time.Millisecond)
	}
}
func TestIndependentApplicationQueuedStartupCancellation(t *testing.T) {
	for _, ownerClose := range []bool{false, true} {
		name := "caller"
		if ownerClose {
			name = "owner"
		}
		t.Run(name, func(t *testing.T) {
			f := integrated(t, nil)
			f.store.Writer.SetMaxOpenConns(1)
			held, e := f.store.Writer.Conn(context.Background())
			if e != nil {
				t.Fatal(e)
			}
			defer held.Close()
			firstCtx, cancelFirst := context.WithCancel(context.Background())
			defer cancelFirst()
			before := f.store.Writer.Stats().WaitCount
			first := make(chan error, 1)
			go func() { first <- f.app.startBackground(firstCtx) }()
			independentWaitStartupSQL(t, f, before)
			secondCtx, cancelSecond := context.WithCancel(context.Background())
			defer cancelSecond()
			second := make(chan error, 1)
			go func() { second <- f.app.startBackground(secondCtx) }()
			independentWaitQueuedStartup(t)
			if !ownerClose {
				cancelSecond()
				select {
				case e := <-second:
					if !errors.Is(e, context.Canceled) {
						t.Fatal("queued caller did not preserve cancellation", e)
					}
				case <-time.After(time.Second):
					cancelFirst()
					t.Fatal("queued cancellation waited for unrelated holder")
				}
				select {
				case e := <-first:
					t.Fatal("canceling queued caller stopped unrelated holder", e)
				default:
				}
				if f.store.Writer.Stats().InUse != 1 {
					t.Fatal("actual held borrowed connection changed")
				}
				cancelFirst()
				select {
				case e := <-first:
					if !errors.Is(e, context.Canceled) {
						t.Fatal("first caller cancellation lost", e)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("first startup did not join")
				}
			} else {
				closed := make(chan struct{})
				go func() { f.app.Close(); close(closed) }()
				for _, done := range []chan error{first, second} {
					select {
					case e := <-done:
						if !errors.Is(e, context.Canceled) {
							t.Fatal("owner cancellation lost", e)
						}
					case <-time.After(2 * time.Second):
						t.Fatal("owner close did not cancel holder and waiter")
					}
				}
				select {
				case <-closed:
				case <-time.After(2 * time.Second):
					t.Fatal("owner Close did not join all accepted startups")
				}
			}
			held.Close()
			var n int
			if e := f.store.Reader.QueryRow("SELECT COUNT(*) FROM users").Scan(&n); e != nil {
				t.Fatal("borrowed Store not alive", e)
			}
		})
	}
}

func independentWaitStartupSQL(t *testing.T, f *bootFixture, before int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for f.store.Writer.Stats().WaitCount <= before {
		if time.Now().After(deadline) {
			t.Fatal("startup never reached actual writer-pool wait")
		}
		time.Sleep(time.Millisecond)
	}
}
