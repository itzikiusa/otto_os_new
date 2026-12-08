//go:build !otto_git_plugin_only

package backupgit

import (
	"context"
	"errors"
	"otto/internal/backup/archive"
	"otto/internal/gitservice"
	"testing"
	"time"
)

func TestTransportRequiresActualHostAndLifecycle(t *testing.T) {
	var typedNil *archive.Engine
	if tr, e := New(typedNil, gitservice.Options{Lifecycle: context.Background()}); tr != nil || e == nil {
		t.Fatal("typednil actual archive host accepted")
	}
	if tr, e := New(nil, gitservice.Options{Lifecycle: context.Background()}); tr != nil || e == nil {
		t.Fatal("nil snapshot host accepted")
	}
}
func TestTransportCloseCancelsAndJoinsAdmittedOperation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tr := &Transport{ctx: ctx, cancel: cancel}
	operation, done, e := tr.begin(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	closed := make(chan struct{})
	go func() { defer close(closed); tr.Close() }()
	select {
	case <-operation.Done():
	case <-time.After(time.Second):
		t.Fatal("Close did not cancel admitted work")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before admitted operation joined")
	default:
	}
	done()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	if _, _, e = tr.begin(context.Background()); e == nil {
		t.Fatal("closed transport admitted work")
	}
}
func TestTransportCanceledRequestCannotAdmitWork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := &Transport{ctx: ctx, cancel: cancel}
	request, stop := context.WithCancel(context.Background())
	stop()
	if _, _, e := tr.begin(request); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	tr.Close()
}
