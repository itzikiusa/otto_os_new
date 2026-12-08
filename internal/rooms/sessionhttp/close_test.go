package sessionhttp

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type heldCloseBody struct {
	readStarted, closeStarted, release chan struct{}
	readOnce, closeOnce                sync.Once
}

func (b *heldCloseBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.readStarted) })
	<-b.closeStarted
	return 0, io.EOF
}
func (b *heldCloseBody) Close() error {
	b.closeOnce.Do(func() { close(b.closeStarted) })
	<-b.release
	return nil
}

func TestCloseTimeoutRetainsAdmittedBodyOwnershipForRetry(t *testing.T) {
	f := setup(t)
	body := &heldCloseBody{readStarted: make(chan struct{}), closeStarted: make(chan struct{}), release: make(chan struct{})}
	request := httptest.NewRequest("POST", "http://127.0.0.1/api/v1/room-join", body)
	request.Header.Set("Content-Type", "application/json")
	handlerDone := make(chan struct{})
	go func() { defer close(handlerDone); f.h.ServeHTTP(httptest.NewRecorder(), request) }()
	var release sync.Once
	defer func() { release.Do(func() { close(body.release) }); <-handlerDone }()
	select {
	case <-body.readStarted:
	case <-time.After(time.Second):
		t.Fatal("actual route did not admit body extraction")
	}
	first, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if e := f.h.Close(first); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("first Close lost incomplete body ownership: %v", e)
	}
	select {
	case <-body.closeStarted:
	default:
		t.Fatal("shutdown did not close admitted body")
	}
	retry := make(chan error, 1)
	go func() { retry <- f.h.Close(context.Background()) }()
	select {
	case e := <-retry:
		t.Fatalf("repeated Close abandoned body cleanup: %v", e)
	case <-time.After(30 * time.Millisecond):
	}
	release.Do(func() { close(body.release) })
	select {
	case e := <-retry:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("repeated Close failed to join released cleanup")
	}
	select {
	case <-handlerDone:
	default:
		t.Fatal("Close returned before admitted handler finished")
	}
}
