package sourcehttp

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

type deliveryMeterConn struct {
	net.Conn
	written *atomic.Uint64
}

func (c *deliveryMeterConn) Write(raw []byte) (int, error) {
	n, err := c.Conn.Write(raw)
	c.written.Add(uint64(n))
	return n, err
}

// This probes the actual Go1.27 public primitive independently of the future
// source pool. A raw-byte counter is sampled after CONNECT/TLS initialization;
// only the single HTTP/1 request owns the connection during each measured hop.
func TestPublicClientConnSingleH1AttemptWireObservations(t *testing.T) {
	for _, secure := range []bool{false, true} {
		for _, mode := range []string{"zero", "partial", "delivered"} {
			t.Run(map[bool]string{false: "plain", true: "tls"}[secure]+"/"+mode, func(t *testing.T) {
				var receipts atomic.Int32
				handler := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
					if request.URL.Path == "/effect" {
						receipts.Add(1)
						connection, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = connection.Close()
						return
					}
					_, _ = io.WriteString(w, "ready")
				})
				server := httptest.NewUnstartedServer(handler)
				if secure {
					server.StartTLS()
				} else {
					server.Start()
				}
				defer server.Close()
				var written atomic.Uint64
				var fail atomic.Bool
				base := http.DefaultTransport.(*http.Transport).Clone()
				base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
				base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
					connection, err := (&net.Dialer{}).DialContext(ctx, network, address)
					if err != nil {
						return nil, err
					}
					fault := &retryFaultConn{Conn: connection, fail: &fail, partial: mode == "partial"}
					return &deliveryMeterConn{Conn: fault, written: &written}, nil
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				target, _ := url.Parse(server.URL)
				connection, err := base.NewClientConn(ctx, target.Scheme, target.Host)
				if err != nil {
					t.Fatal(err)
				}
				defer connection.Close()
				prime, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/prime", nil)
				response, err := connection.RoundTrip(prime)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
				before := written.Load()
				fail.Store(mode != "delivered")
				request, _ := http.NewRequestWithContext(ctx, "POST", server.URL+"/effect", nil)
				request.Header.Set("Idempotency-Key", "synthetic")
				response, err = connection.RoundTrip(request)
				if response != nil {
					_ = response.Body.Close()
				}
				delta := written.Load() - before
				if err == nil {
					t.Fatal("lost/failed response unexpectedly succeeded")
				}
				wantReceipts := int32(0)
				if mode == "delivered" {
					wantReceipts = 1
				}
				if receipts.Load() != wantReceipts {
					t.Fatal("ClientConn replayed a request", receipts.Load(), wantReceipts)
				}
				// Negative control: an unfrozen raw counter includes TLS cleanup
				// after the zero-byte application failure. Production factory
				// freezes at the first failed Write; its positive policy tests
				// above still require a successful safe retry in both protocols.
				if mode == "zero" && secure && delta == 0 {
					t.Error("raw TLS counter no longer demonstrates cleanup overcount")
				}
				if mode == "zero" && !secure && delta != 0 {
					t.Error("zero write had wire bytes", delta)
				}
				if mode != "zero" && delta == 0 {
					t.Error("partial/delivered write lost wire observation")
				}
			})
		}
	}
}
