package channelshttp

import (
	"context"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestRetainedChannelsHEADRequiresSourceEditFeature(t *testing.T) {
	h, s, _ := channelHTTPFixture(t)
	if _, e := s.Writer.ExecContext(context.Background(), `UPDATE user_feature_grants SET capability='view' WHERE user_id='editor' AND feature='channels'`); e != nil {
		t.Fatal(e)
	}
	get := channelHTTPCall(h, "GET", "/api/v1/workspaces/w/integrations", "editor", "")
	if get.Code != 200 {
		t.Fatal(get.Code, get.Body.String())
	}
	head := channelHTTPCall(h, "HEAD", "/api/v1/workspaces/w/integrations", "editor", "")
	if head.Code != 403 || head.Body.Len() != 0 {
		t.Fatalf("source GET-only View axis: HEAD=%d body=%q", head.Code, head.Body.String())
	}
}
func TestRetainedChannelsHEADPathExtractionHasNoBody(t *testing.T) {
	h, _, _ := channelHTTPFixture(t)
	w := channelHTTPCall(h, "HEAD", "/api/v1/workspaces/%FF/integrations", "root", "")
	if w.Code != 400 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatalf("source HEAD path rejection=%d body=%q headers=%v", w.Code, w.Body.String(), w.Header())
	}
}

type retainedChannelsWriter struct {
	*httptest.ResponseRecorder
	entered, release         chan struct{}
	enteredOnce, releaseOnce sync.Once
}

func (w *retainedChannelsWriter) Write(p []byte) (int, error) {
	w.enteredOnce.Do(func() { close(w.entered) })
	<-w.release
	return 0, io.ErrClosedPipe
}
func (w *retainedChannelsWriter) SetWriteDeadline(time.Time) error {
	w.releaseOnce.Do(func() { close(w.release) })
	return nil
}
func TestRetainedChannelsCloseInterruptsAcceptedResponseWrite(t *testing.T) {
	h, s, _ := channelHTTPFixture(t)
	w := &retainedChannelsWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), release: make(chan struct{})}
	defer w.SetWriteDeadline(time.Now())
	req := httptest.NewRequest("GET", "/api/v1/workspaces/w/integrations", nil)
	req.Header.Set("X-Fixture-User", "root")
	handled := make(chan struct{})
	go func() { defer close(handled); h.ServeHTTP(w, req) }()
	select {
	case <-w.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("response not entered")
	}
	closed := make(chan struct{})
	go func() { h.Close(); close(closed) }()
	stuck := false
	select {
	case <-closed:
	case <-time.After(250 * time.Millisecond):
		stuck = true
	}
	// Release even on failure, before fixture cleanup, so the RED is bounded.
	w.SetWriteDeadline(time.Now())
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not join after fixture release")
	}
	select {
	case <-handled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not join")
	}
	if e := s.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed SQL closed", e)
	}
	if stuck {
		t.Fatal("Close could not interrupt accepted response Write without manual transport deadline")
	}
}
