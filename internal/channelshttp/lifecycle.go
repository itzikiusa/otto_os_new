package channelshttp

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// requestLifetime owns admitted extraction and network work, including the
// cancellation callback that closes the original request body. Dependencies
// remain borrowed until every admitted handler and close callback has joined.
type requestLifetime struct {
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
}

func newRequestLifetime(ctx context.Context) *requestLifetime {
	ctx, cancel := context.WithCancel(ctx)
	return &requestLifetime{ctx: ctx, cancel: cancel}
}
func (l *requestLifetime) Close() {
	l.mu.Lock()
	l.closed = true
	l.cancel()
	l.mu.Unlock()
	l.requests.Wait()
}
func (l *requestLifetime) begin(w http.ResponseWriter, request *http.Request) (*http.Request, func(), bool) {
	l.mu.Lock()
	if l.closed || l.ctx.Err() != nil {
		l.mu.Unlock()
		http.Error(w, "Channels runtime is closed", 503)
		return request, nil, false
	}
	l.requests.Add(1)
	l.mu.Unlock()
	ctx, cancel := context.WithCancel(request.Context())
	body := request.Body
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(l.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
		if body != nil {
			_ = body.Close()
		}
	})
	return request.WithContext(ctx), func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
		l.requests.Done()
	}, true
}
