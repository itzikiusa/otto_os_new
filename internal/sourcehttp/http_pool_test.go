package sourcehttp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/netguard"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceHTTPPoolPrivatePolicy(t *testing.T) {
	// The same actual network policy assertions which rejected the trace gate
	// must apply to the replacement. The rejected experiment remains separate.
	testRetryDeliveryPolicy(t, func(base *http.Transport) http.RoundTripper {
		return newSourceHTTPPool(netguard.NewClientConnFactory(base))
	})
}

func TestSourceHTTPPoolUnknownDeliveryObservationNeverRetries(t *testing.T) {
	var receipts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/prime" {
			_, _ = io.WriteString(w, "ready")
			return
		}
		receipts.Add(1)
		connection, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = connection.Close()
	}))
	defer server.Close()
	base := http.DefaultTransport.(*http.Transport).Clone()
	factory := netguard.NewClientConnFactory(base)
	pool := newSourceHTTPPool(func(request *http.Request) (string, func(context.Context) (netguard.ClientConnection, error), error) {
		key, dial, err := factory(request)
		if err != nil {
			return "", nil, err
		}
		return key, func(ctx context.Context) (netguard.ClientConnection, error) {
			connection, err := dial(ctx)
			// An actual connection with unavailable delivery instrumentation,
			// such as a caller-owned custom TLS dialer, must fail closed.
			connection.WrittenBytes = func() uint64 { return netguard.UnknownWrittenBytes }
			return connection, err
		}, nil
	})
	defer pool.CloseIdleConnections()
	client := &http.Client{Transport: pool, Timeout: 3 * time.Second}
	response, err := client.Get(server.URL + "/prime")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	response, err = client.Get(server.URL + "/effect")
	if response != nil {
		_ = response.Body.Close()
	}
	if err == nil || receipts.Load() != 1 {
		t.Fatal("unknown delivery was treated as zero", err, receipts.Load())
	}
}
