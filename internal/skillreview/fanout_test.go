package skillreview

import (
	"context"
	"errors"
	"otto/internal/sessionmanager"
	"otto/internal/skillmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Both concrete manager launches stop at the private hook BEFORE any PTY is
// opened. The sentinel is synthetic; this proves source task isolation and
// joining, not provider functionality or native session behavior.
func TestSourceReviewerPanicIsIsolatedAndCloseJoinsOtherAcceptedStartup(t *testing.T) {
	var calls atomic.Int32
	first, second, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var released atomic.Bool
	defer func() {
		if released.CompareAndSwap(false, true) {
			close(release)
		}
	}()
	hook := sessionmanager.PreSpawnHookFunc(func(ctx context.Context, _ workspaces.Workspace, _, _ string, _ *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		if calls.Add(1) == 1 {
			close(first)
			panic("private review before-PTY sentinel")
		}
		close(second)
		<-ctx.Done()
		close(cancelled)
		<-release
		panic("private review cancelled before-PTY sentinel")
	})
	r, u, ws := runtimeFixture(t, hook)
	dir, _ := r.o.Library.SkillDir("fixture")
	write(t, filepath.Join(dir, "SKILL.md"), "---\nname: fixture\ndescription: Use when verifying owned fixtures.\n---\n# Example\nRead input.\n")
	v, e := r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillReviewReq{SkillName: "fixture", Providers: []string{"fixture", "fixture"}})
	if e != nil {
		t.Fatal(e)
	}
	for _, ch := range []chan struct{}{first, second} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("private manager hook was not reached")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if e = r.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("Close did not retain unjoined worker: %v", e)
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("owner cancellation not delivered")
	}
	if released.CompareAndSwap(false, true) {
		close(release)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if e = r.Close(ctx2); e != nil {
		t.Fatal(e)
	}
	got, e := r.o.Reviews.Get(ctx2, v.ID)
	if e != nil || got.Status != "cancelled" {
		t.Fatal(got.Status, e)
	}
}
