package sourcehttp

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type retryFaultConn struct {
	net.Conn
	fail    *atomic.Bool
	partial bool
}

func (c *retryFaultConn) Write(raw []byte) (int, error) {
	if c.fail.CompareAndSwap(true, false) {
		n := 0
		if c.partial {
			var err error
			n, err = c.Conn.Write(raw[:min(8, len(raw))])
			if err != nil {
				return n, err
			}
		}
		return n, &net.OpError{Op: "write", Net: "tcp", Err: syscall.EPIPE}
	}
	return c.Conn.Write(raw)
}

func TestRejectedTraceGateLosesNotDeliveredNegativeControl(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "tls"}[secure], func(t *testing.T) {
			receipts, dials, err := retryFaultExchange(t, secure, false, func(base *http.Transport) http.RoundTripper { return &sourceRetryTransport{base: base} })
			if !errors.Is(err, errHTTP1Replay) || receipts != 0 || dials != 2 {
				t.Fatal("rejected prototype no longer exposes measured zero-write failure", err, receipts, dials)
			}
		})
	}
}

func testRetryDeliveryPolicy(t *testing.T, transport func(*http.Transport) http.RoundTripper) {
	t.Helper()
	for _, partial := range []bool{false, true} {
		for _, secure := range []bool{false, true} {
			name := map[bool]string{false: "zero", true: "partial"}[partial] + "/" + map[bool]string{false: "plain", true: "tls"}[secure]
			t.Run(name, func(t *testing.T) {
				receipts, dials, err := retryFaultExchange(t, secure, partial, transport)
				if partial {
					if err == nil || receipts != 0 {
						t.Errorf("partial write retried: error=%v delivered=%d dials=%d", err, receipts, dials)
					}
				} else if err != nil || receipts != 1 || dials != 2 {
					t.Errorf("NotDelivered retry lost: error=%v delivered=%d dials=%d", err, receipts, dials)
				}
			})
		}
	}
}

func retryFaultExchange(t *testing.T, secure, partial bool, transport func(*http.Transport) http.RoundTripper) (int32, int32, error) {
	t.Helper()
	var receipts, dials atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/effect" {
			receipts.Add(1)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	if secure {
		server.StartTLS()
	} else {
		server.Start()
	}
	defer server.Close()
	var fail atomic.Bool
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		connection, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if dials.Add(1) == 1 {
			return &retryFaultConn{Conn: connection, fail: &fail, partial: partial}, nil
		}
		return connection, nil
	}
	roundTripper := transport(base)
	if closer, ok := roundTripper.(interface{ CloseIdleConnections() }); ok {
		defer closer.CloseIdleConnections()
	}
	client := &http.Client{Transport: roundTripper, Timeout: 3 * time.Second}
	response, err := client.Get(server.URL + "/prime")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	fail.Store(true)
	request, _ := http.NewRequest("POST", server.URL+"/effect", nil)
	request.Header.Set("Idempotency-Key", "synthetic")
	response, err = client.Do(request)
	if response != nil {
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
	}
	return receipts.Load(), dials.Load(), err
}

func TestHTTPRetryGateKeepsRedirectHopsPoolingAndCallerTrace(t *testing.T) {
	var calls, got, wrote atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		if q.Header.Get("X-Fixture") != "retained" {
			t.Error("caller header lost")
		}
		switch q.URL.Path {
		case "/start":
			http.Redirect(w, q, "/middle", 302)
		case "/middle":
			http.Redirect(w, q, "/done", 307)
		default:
			_, _ = io.WriteString(w, "done")
		}
	}))
	defer server.Close()
	base := http.DefaultTransport.(*http.Transport).Clone()
	defer base.CloseIdleConnections()
	client := &http.Client{Transport: &sourceRetryTransport{base: base}, Timeout: 3 * time.Second}
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		got.Add(1)
		if got.Load() > 1 && !info.Reused {
			t.Error("redirect lost client pool")
		}
	}, WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			wrote.Add(1)
		}
	}}
	request, _ := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace), "GET", server.URL+"/start", nil)
	request.Header.Set("X-Fixture", "retained")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || strings.TrimSpace(string(body)) != "done" || calls.Load() != 3 || got.Load() != 3 || wrote.Load() != 3 {
		t.Fatal(string(body), err, calls.Load(), got.Load(), wrote.Load())
	}
}
