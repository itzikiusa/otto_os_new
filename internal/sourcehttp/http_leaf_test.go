package sourcehttp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	legacyhttp2 "otto/third_party/http2-v0.61.0/http2"
)

// Retained candidate gate, now also selected by production. Prove the pinned leaf
// registers the public Go1.27 generic ClientConn protocol interface directly,
// reusing its actual TLS connection without a second ALPN probe or redial.
func TestCandidateHTTP2LeafPublicClientConnRegistration(t *testing.T) {
	address, connections, _, _ := h2PolicyPeer(t, "plain-success")
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	if _, err := legacyhttp2.ConfigureTransports(base); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	target, _ := url.Parse(address)
	connection, err := base.NewClientConn(ctx, target.Scheme, target.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	request, _ := http.NewRequestWithContext(ctx, "GET", address+"/prime", nil)
	response, err := connection.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.ProtoMajor != 2 || connections.Load() != 1 {
		t.Fatal("candidate changed ALPN/connection ownership", response.Proto, connections.Load())
	}
}

func TestCandidateHTTP2LeafGOAWAYCarriesUnprocessedProof(t *testing.T) {
	address, _, _, _ := h2PolicyPeer(t, "goaway")
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	if _, err := legacyhttp2.ConfigureTransports(base); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	target, _ := url.Parse(address)
	connection, err := base.NewClientConn(ctx, target.Scheme, target.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	prime, _ := http.NewRequestWithContext(ctx, "GET", address+"/prime", nil)
	response, err := connection.RoundTrip(prime)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	request, _ := http.NewRequestWithContext(ctx, "GET", address+"/retry", nil)
	response, err = connection.RoundTrip(request)
	if response != nil {
		_ = response.Body.Close()
	}
	var proof *legacyhttp2.UnprocessedPeerGoAwayError
	if !errors.As(err, &proof) || proof.Code != legacyhttp2.ErrCodeNo || proof.LastStreamID != 1 || proof.StreamID != 3 {
		t.Fatalf("missing exact peer unprocessed proof: %T %v proof=%+v", err, err, proof)
	}
}

// The typed proof is per stream, not a connection-wide hint. Included streams
// and ordinary EOF must never become safely replayable requests.
func TestCandidateHTTP2LeafGOAWAYBoundaryAndCode(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		prime        bool
		proof        bool
		code         legacyhttp2.ErrCode
		last, stream uint32
		debug        string
	}{
		{"goaway", true, true, legacyhttp2.ErrCodeNo, 1, 3, ""},
		{"goaway-first", false, true, legacyhttp2.ErrCodeNo, 0, 1, ""},
		{"goaway-internal", true, true, legacyhttp2.ErrCodeInternal, 1, 3, ""},
		{"goaway-first-internal", false, true, legacyhttp2.ErrCodeInternal, 0, 1, ""},
		{"goaway-included", true, false, 0, 0, 0, ""},
		{"delivered-eof", true, false, 0, 0, 0, ""},
		{"goaway-repeated", true, true, legacyhttp2.ErrCodeNo, 1, 3, "first"},
		{"goaway-repeated-error", true, true, legacyhttp2.ErrCodeInternal, 1, 3, "first"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			address, connections, requests, _ := h2PolicyPeer(t, tc.mode)
			base := http.DefaultTransport.(*http.Transport).Clone()
			base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
			if _, err := legacyhttp2.ConfigureTransports(base); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			target, _ := url.Parse(address)
			conn, err := base.NewClientConn(ctx, target.Scheme, target.Host)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			exchange := func(path string) error {
				r, _ := http.NewRequestWithContext(ctx, "GET", address+path, nil)
				resp, err := conn.RoundTrip(r)
				if resp != nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				return err
			}
			if tc.prime {
				if err := exchange("/prime"); err != nil {
					t.Fatal(err)
				}
			}
			err = exchange("/retry")
			if err == nil {
				t.Fatal("real peer failure incorrectly became a response")
			}
			var proof *legacyhttp2.UnprocessedPeerGoAwayError
			found := errors.As(err, &proof)
			if found != tc.proof {
				t.Fatalf("stream proof=%v want=%v error=%T %v", found, tc.proof, err, err)
			}
			if found && (proof.Code != tc.code || proof.LastStreamID != tc.last || proof.StreamID != tc.stream || proof.DebugData != tc.debug) {
				t.Fatalf("incorrect peer proof: %+v", proof)
			}
			if connections.Load() != 1 || requests.Load() != 1 {
				t.Fatal("single ClientConn silently replayed", connections.Load(), requests.Load())
			}
		})
	}
}

func candidateHTTP2Pool(base *http.Transport) *sourceHTTPPool {
	return newSourceHTTPPool(sourceHTTPConnectionFactory(base))
}

func TestCandidateHTTP2PoolNACKAndConcurrentStream(t *testing.T) {
	testHTTPPoolH2ProtocolNACKAndConcurrentStream(t, candidateHTTP2Pool)
}

func TestCandidateHTTP2PoolRetryBudgetAndDenials(t *testing.T) {
	for _, tc := range []struct {
		mode                  string
		attempts, connections int32
	}{
		{"refused-always", 3, 1}, {"goaway-always", 3, 3},
		{"goaway-internal", 1, 1}, {"goaway-included", 1, 1},
		{"goaway-repeated-error", 1, 1}, {"delivered-eof", 1, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			address, connections, requests, _ := h2PolicyPeer(t, tc.mode)
			base := http.DefaultTransport.(*http.Transport).Clone()
			base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
			pool := candidateHTTP2Pool(base)
			defer pool.CloseIdleConnections()
			client := &http.Client{Transport: pool, Timeout: 3 * time.Second}
			resp, err := client.Get(address + "/prime")
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			resp, err = client.Get(address + "/retry")
			if resp != nil {
				_ = resp.Body.Close()
			}
			if err == nil || requests.Load() != tc.attempts || connections.Load() != tc.connections {
				t.Fatalf("retry policy error=%v attempts=%d want=%d connections=%d want=%d", err, requests.Load(), tc.attempts, connections.Load(), tc.connections)
			}
		})
	}
}

func TestCandidateHTTP2PoolCancellationBeforeRetryDial(t *testing.T) {
	address, connections, requests, _ := h2PolicyPeer(t, "goaway")
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	pool := candidateHTTP2Pool(base)
	defer pool.CloseIdleConnections()
	original := pool.factory
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var calls atomic.Int32
	pool.factory = func(r *http.Request) (string, func(context.Context) (netguard.ClientConnection, error), error) {
		key, dial, err := original(r)
		if calls.Add(1) == 2 {
			cancel()
		}
		return key, dial, err
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", address+"/retry", nil)
	_, err := pool.RoundTrip(req)
	if !errors.Is(err, context.Canceled) || requests.Load() != 1 || connections.Load() != 1 {
		t.Fatal("canceled retry redialed or lost error", err, requests.Load(), connections.Load())
	}
}

func TestCandidateHTTP2PoolRejectsEveryNonNoErrorCode(t *testing.T) {
	for code := legacyhttp2.ErrCodeProtocol; code <= legacyhttp2.ErrCodeHTTP11Required; code++ {
		t.Run(fmt.Sprint(uint32(code)), func(t *testing.T) {
			address, connections, requests, _ := h2PolicyPeer(t, fmt.Sprintf("goaway-code-%d", code))
			base := http.DefaultTransport.(*http.Transport).Clone()
			base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
			pool := candidateHTTP2Pool(base)
			defer pool.CloseIdleConnections()
			client := &http.Client{Transport: pool, Timeout: 3 * time.Second}
			resp, err := client.Get(address + "/prime")
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			resp, err = client.Get(address + "/retry")
			if resp != nil {
				_ = resp.Body.Close()
			}
			var proof *legacyhttp2.UnprocessedPeerGoAwayError
			if !errors.As(err, &proof) || proof.Code != code || proof.StreamID != 3 || proof.LastStreamID != 1 || requests.Load() != 1 || connections.Load() != 1 {
				t.Fatalf("non-NO_ERROR policy: code=%v error=%v proof=%+v requests=%d connections=%d", code, err, proof, requests.Load(), connections.Load())
			}
		})
	}
}

func TestCandidateHTTP2FactoryPreservesHTTP1ZeroAndPartialWrites(t *testing.T) {
	testRetryDeliveryPolicy(t, func(base *http.Transport) http.RoundTripper { return candidateHTTP2Pool(base) })
}

func TestCandidateHTTP2FactoryPreservesHTTP1ALPNTransition(t *testing.T) {
	testHTTPPoolDoesNotReplayH1AcrossALPNTransition(t, candidateHTTP2Pool)
}

func TestCandidateHTTP2PoolCloseIdleJoinsActiveCleanup(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			_, _ = io.WriteString(w, "finished")
		case <-r.Context().Done():
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	pool := candidateHTTP2Pool(base)
	defer pool.CloseIdleConnections()
	client := &http.Client{Transport: pool, Timeout: 3 * time.Second}
	done := make(chan error, 1)
	go func() {
		response, err := client.Get(server.URL)
		if response != nil {
			if response.ProtoMajor != 2 {
				t.Error("not H2", response.Proto)
			}
			_, err = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("active H2 did not start")
	}
	pool.CloseIdleConnections()
	select {
	case err := <-done:
		t.Fatal("CloseIdle interrupted active H2", err)
	default:
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		pool.mu.Lock()
		remaining := len(pool.connections)
		pool.mu.Unlock()
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retired H2 did not join cleanup")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCandidateHTTP2PoolGOAWAYPreservesIncludedActiveStream(t *testing.T) {
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	address, connections, requests, held := h2PolicyPeer(t, "goaway-held", release)
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	pool := candidateHTTP2Pool(base)
	defer pool.CloseIdleConnections()
	client := &http.Client{Transport: pool, Timeout: 3 * time.Second}
	response, err := client.Get(address + "/prime")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	done := make(chan error, 1)
	go func() {
		response, err := client.Get(address + "/held")
		if response != nil {
			if response.StatusCode != 200 || response.ProtoMajor != 2 {
				t.Error("included stream response changed", response.Status, response.Proto)
			}
			_, err = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
		done <- err
	}()
	select {
	case <-held:
	case <-time.After(time.Second):
		t.Fatal("older included stream did not start")
	}
	response, err = client.Get(address + "/retry")
	if response != nil {
		_ = response.Body.Close()
	}
	if err != nil || requests.Load() != 2 || connections.Load() != 2 {
		t.Fatalf("excluded stream was not replaced independently: error=%v requests=%d connections=%d", err, requests.Load(), connections.Load())
	}
	select {
	case err := <-done:
		t.Fatal("included older stream completed or was interrupted before release", err)
	default:
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("included older stream failed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("included older stream failed to complete")
	}
}

func TestCandidateHTTP2PoolUncloneableBodyNeverRetriesProof(t *testing.T) {
	address, connections, requests, _ := h2PolicyPeer(t, "goaway")
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	pool := candidateHTTP2Pool(base)
	defer pool.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "POST", address+"/retry", io.NopCloser(strings.NewReader("synthetic-uncloneable")))
	if request.GetBody != nil {
		t.Fatal("fixture accidentally made body cloneable")
	}
	response, err := pool.RoundTrip(request)
	if response != nil {
		_ = response.Body.Close()
	}
	var proof *legacyhttp2.UnprocessedPeerGoAwayError
	if !errors.As(err, &proof) || proof.Code != legacyhttp2.ErrCodeNo || proof.StreamID != 1 || proof.LastStreamID != 0 {
		t.Fatalf("lost typed NO_ERROR exclusion proof: %v %+v", err, proof)
	}
	if requests.Load() != 1 || connections.Load() != 1 {
		t.Fatal("uncloneable body was replayed", requests.Load(), connections.Load())
	}
}
