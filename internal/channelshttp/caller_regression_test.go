package channelshttp

import (
	"context"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type retainedChannelsCallerBody struct {
	entered, closed chan struct{}
	enter, close    sync.Once
}

func (b *retainedChannelsCallerBody) Read([]byte) (int, error) {
	b.enter.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *retainedChannelsCallerBody) Close() error {
	b.close.Do(func() { close(b.closed) })
	return nil
}
func TestRetainedChannelsCallerCancellationInterruptsAdmittedExtractor(t *testing.T) {
	h, s, _ := channelHTTPFixture(t)
	body := &retainedChannelsCallerBody{entered: make(chan struct{}), closed: make(chan struct{})}
	defer body.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest("PUT", "/api/v1/workspaces/w/integrations/telegram", body).WithContext(ctx)
	r.Header.Set("X-Fixture-User", "root")
	r.Header.Set("Content-Type", "application/json")
	handled := make(chan struct{})
	go func() { defer close(handled); h.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("extractor not entered")
	}
	cancel()
	stuck := false
	select {
	case <-handled:
	case <-time.After(250 * time.Millisecond):
		stuck = true
	}
	// Always retire the synthetic body before fixture cleanup, including RED.
	body.Close()
	select {
	case <-handled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler not joined after fixture release")
	}
	if e := s.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed SQL closed", e)
	}
	if stuck {
		t.Fatal("canceled caller left admitted extractor blocked until manual Body.Close")
	}
}
