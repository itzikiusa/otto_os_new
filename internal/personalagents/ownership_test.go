package personalagents

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSourceRunPoolFairCancelAndPermitRelease(t *testing.T) {
	pool := NewRunPool(1)
	release, e := pool.Acquire(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	blocked := make(chan error, 1)
	go func() {
		r, e := pool.Acquire(ctx)
		if r != nil {
			r()
		}
		blocked <- e
	}()
	cancel()
	if e := <-blocked; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	release()
	release()
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	r, e := pool.Acquire(ctx)
	if e != nil {
		t.Fatal(e)
	}
	r()
	for _, tc := range []struct {
		s    string
		want uint64
	}{{"", 2}, {"0", 2}, {" 3", 2}, {"3 ", 2}, {"+3", 3}, {"-1", 2}, {"999999999999999999999999", 2}, {"4", 4}} {
		if got := ConcurrencyFromEnv(&tc.s); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
func TestSourceAgentClaimsAndRegisteredCancelIdentity(t *testing.T) {
	a := ClaimIdle("private-agent-ownership")
	if a == nil {
		t.Fatal("claim")
	}
	if ClaimIdle("private-agent-ownership") != nil {
		t.Fatal("parallel same agent")
	}
	a.Release()
	a.Release()
	b := ClaimIdle("private-agent-ownership")
	if b == nil {
		t.Fatal("not released")
	}
	defer b.Release()
	r := registerRunCancel("private-run-identity")
	if !CancelRun("private-run-identity") {
		t.Fatal("not registered")
	}
	select {
	case <-r.ctx.Done():
	default:
		t.Fatal("wrong signal")
	}
	r.release()
	next := registerRunCancel("private-run-identity")
	defer next.release()
	r.release()
	if !CancelRun("private-run-identity") {
		t.Fatal("old guard removed replacement")
	}
	if CancelRun("not-a-live-run") {
		t.Fatal("false active success")
	}
}
