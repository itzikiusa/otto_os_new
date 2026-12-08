package gitservice

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestAbortCleanupDetachedBoundedAndOwned(t *testing.T) {
	life, cancel := context.WithCancel(context.Background())
	options := Options{Lifecycle: life, GitBinary: "/private/absent/git", Environment: []string{"HOME=/private/fixture", "GIT_CONFIG_GLOBAL=/dev/null"}, PersonInitiated: true, LocalTimeout: time.Second}
	owner := New(t.TempDir(), options)
	cancel()
	cleanup, ctx, release, e := owner.beginAbortCleanup(life)
	if e != nil {
		t.Fatal(e)
	}
	if ctx.Err() != nil || cleanup.lifecycle.Err() != nil {
		t.Fatal("abort inherited canceled lifetime")
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > time.Second {
		t.Fatal("missing bounded cleanup deadline", deadline)
	}
	if cleanup.path != owner.path || cleanup.options.GitBinary != options.GitBinary || !reflect.DeepEqual(cleanup.options.Environment, options.Environment) || !cleanup.options.PersonInitiated {
		t.Fatal("abort changed repository or security options")
	}
	closed := make(chan struct{})
	go func() { owner.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close did not retain abort ownership")
	case <-time.After(10 * time.Millisecond):
	}
	release()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not join released cleanup")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("released cleanup remains live", ctx.Err())
	}
	if _, _, _, e = owner.beginAbortCleanup(context.Background()); e == nil {
		t.Fatal("closed owner admitted abort")
	}
}

func TestAbortCleanupDeadlineAndRequestValues(t *testing.T) {
	type key struct{}
	owner := New(t.TempDir(), Options{LocalTimeout: 10 * time.Millisecond})
	defer owner.Close()
	request, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "private"))
	cancel()
	cleanup, ctx, release, e := owner.beginAbortCleanup(request)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	if ctx.Value(key{}) != "private" {
		t.Fatal("lost request context values")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("cleanup budget not enforced")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal(ctx.Err())
	}
	<-cleanup.lifecycle.Done()
}
