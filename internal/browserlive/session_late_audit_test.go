package browserlive

import (
	"context"
	"testing"
	"time"
)

func TestLiveSessionCanceledOutwardStillAuditsDenial(t *testing.T) {
	f := newSessionFixture(t)
	h := &sessionCaptureHooks{wait: true, entered: make(chan struct{})}
	s := sessionWithHooks(t, f, h, SessionOptions{})
	done := make(chan struct{})
	go func() {
		s.HoldOutward(context.Background(), Paused{RequestID: "late", Method: "DELETE", URL: "https://1.1.1.1/path?secret=x"}, nil)
		close(done)
	}()
	select {
	case <-h.entered:
	case <-time.After(time.Second):
		t.Fatal("approval not waiting")
	}
	s.Close(context.Background(), "closed")
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("outward task did not finish")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.audits) != 1 || h.audits[0].Action != "browser.live.outward" {
		t.Fatal("close lost denied outward audit", h.audits)
	}
}
