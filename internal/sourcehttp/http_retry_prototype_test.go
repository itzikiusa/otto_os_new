package sourcehttp

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
)

var errHTTP1Replay = errors.New("HTTP/1 response lost after request write; automatic replay blocked")

// REJECTED TEST-ONLY PROTOTYPE. WroteRequest can run before Transport flushes
// its existing buffered writer. The zero-write private-peer fixture therefore
// disproves its ability to distinguish NotDelivered from a completed send.
// Keep the experiment visible; this transport is never used by Executor.
type sourceRetryTransport struct{ base http.RoundTripper }

func (t *sourceRetryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(request.Context())
	var mu sync.Mutex
	written, http2, blocked := false, false, false
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			isHTTP2 := false
			if connection, ok := info.Conn.(interface{ ConnectionState() tls.ConnectionState }); ok {
				isHTTP2 = connection.ConnectionState().NegotiatedProtocol == "h2"
			}
			mu.Lock()
			http2 = isHTTP2
			refuse := written && !isHTTP2
			blocked = blocked || refuse
			mu.Unlock()
			if refuse {
				// getConn invokes this before roundTrip can enqueue its write.
				// HTTP/1 owns this connection exclusively; never close H2 here.
				cancel(errHTTP1Replay)
				_ = info.Conn.Close()
			}
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			mu.Lock()
			written = written || info.Err == nil && !http2
			mu.Unlock()
		},
	}
	copy := request.WithContext(httptrace.WithClientTrace(ctx, trace))
	response, err := t.base.RoundTrip(copy)
	mu.Lock()
	refused := blocked
	mu.Unlock()
	if refused {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		cancel(errHTTP1Replay)
		return nil, errHTTP1Replay
	}
	if err != nil {
		cancel(err)
		return response, err
	}
	response.Body = &retryResponseBody{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

func (t *sourceRetryTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

type retryResponseBody struct {
	io.ReadCloser
	cancel context.CancelCauseFunc
}

func (b *retryResponseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel(nil)
	return err
}
