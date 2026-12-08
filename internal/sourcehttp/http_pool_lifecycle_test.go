package sourcehttp

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"otto/internal/netguard"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceHTTPPoolRetainsMoreThan100IdleConnections(t *testing.T) {
	const count = 101
	var accepts atomic.Int32
	var arrived [2]atomic.Int32
	all := []chan struct{}{make(chan struct{}), make(chan struct{})}
	release := []chan struct{}{make(chan struct{}), make(chan struct{})}
	var released [2]sync.Once
	unblock := func(wave int) { released[wave].Do(func() { close(release[wave]) }) }
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		wave := 0
		if q.URL.Path == "/second" {
			wave = 1
		}
		if arrived[wave].Add(1) == count {
			close(all[wave])
		}
		select {
		case <-release[wave]:
			_, _ = io.WriteString(w, "ok")
		case <-q.Context().Done():
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			accepts.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	defer unblock(0)
	defer unblock(1)
	pool := newSourceHTTPPool(netguard.NewClientConnFactory(http.DefaultTransport.(*http.Transport).Clone()))
	defer pool.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := &http.Client{Transport: pool}
	for wave, path := range []string{"/first", "/second"} {
		var done sync.WaitGroup
		for range count {
			done.Add(1)
			go func() {
				defer done.Done()
				request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+path, nil)
				response, err := client.Do(request)
				if err != nil {
					t.Error(err)
					return
				}
				_, err = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
				if err != nil {
					t.Error(err)
				}
			}()
		}
		select {
		case <-all[wave]:
		case <-ctx.Done():
			t.Fatal("parallel private requests did not reach peer", ctx.Err())
		}
		unblock(wave)
		done.Wait()
	}
	if accepts.Load() != count {
		t.Fatal("unsupported idle-count cap forced new connections", accepts.Load(), count)
	}
}

func TestSourceHTTPPoolIdleExpiryPreservesActiveResponseThenCloses(t *testing.T) {
	closed, release := make(chan struct{}), make(chan struct{})
	var releaseOnce, closeOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(w, "kept")
		case <-q.Context().Done():
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			closeOnce.Do(func() { close(closed) })
		}
	}
	server.Start()
	defer server.Close()
	defer unblock()
	pool := newSourceHTTPPool(netguard.NewClientConnFactory(http.DefaultTransport.(*http.Transport).Clone()))
	// Shorten only this private fixture's clock interval, keeping the actual
	// network/connection/timer/body-ownership path rather than mocking cleanup.
	pool.idleTTL = 15 * time.Millisecond
	defer pool.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	response, err := (&http.Client{Transport: pool}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
		t.Fatal("active response expired as idle")
	case <-time.After(3 * pool.idleTTL):
	}
	unblock()
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || string(body) != "kept" {
		t.Fatal("idle timer interrupted active body", string(body), err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("idle timer did not close completed connection")
	}
}

func TestSourceHTTPPoolCloseIdlePreservesActiveBodyAndCancelsCleanly(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "finish", true: "cancel"}[cancelled], func(t *testing.T) {
			started, release, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var once sync.Once
			var closeOnce sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
				close(started)
				select {
				case <-release:
					_, _ = io.WriteString(w, "complete")
				case <-q.Context().Done():
				}
			}))
			server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateClosed {
					closeOnce.Do(func() { close(closed) })
				}
			}
			server.Start()
			defer server.Close()
			defer unblock()
			base := http.DefaultTransport.(*http.Transport).Clone()
			pool := newSourceHTTPPool(netguard.NewClientConnFactory(base))
			defer pool.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			request, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
			response, err := (&http.Client{Transport: pool}).Do(request)
			if err != nil {
				t.Fatal(err)
			}
			<-started
			pool.CloseIdleConnections()
			if cancelled {
				cancel()
			} else {
				unblock()
			}
			body, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if cancelled {
				if err == nil {
					t.Error("cancelled active body succeeded")
				}
			} else if err != nil || string(body) != "complete" {
				t.Fatal("idle close interrupted active body", string(body), err)
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("retired active connection was not closed after body cleanup")
			}
		})
	}
}

func TestSourceHTTPPoolDoesNotReplayH1AcrossALPNTransition(t *testing.T) {
	testHTTPPoolDoesNotReplayH1AcrossALPNTransition(t, func(base *http.Transport) *sourceHTTPPool {
		return newSourceHTTPPool(netguard.NewClientConnFactory(base))
	})
}

func testHTTPPoolDoesNotReplayH1AcrossALPNTransition(t *testing.T, makePool func(*http.Transport) *sourceHTTPPool) {
	t.Helper()
	var transition atomic.Bool
	var sideEffects, connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/effect":
			if q.ProtoMajor != 1 {
				t.Error("initial side effect not HTTP1", q.Proto)
			}
			sideEffects.Add(1)
			transition.Store(true)
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = connection.Close()
		default:
			_, _ = io.WriteString(w, "ready")
		}
	}))
	server.EnableHTTP2 = true
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		config := server.TLS.Clone()
		config.GetConfigForClient = nil
		if transition.Load() {
			config.NextProtos = []string{"h2", "http/1.1"}
		} else {
			config.NextProtos = []string{"http/1.1"}
		}
		return config, nil
	}}
	server.StartTLS()
	defer server.Close()
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	pool := makePool(base)
	defer pool.CloseIdleConnections()
	client := &http.Client{Transport: pool, Timeout: 3 * time.Second}
	response, err := client.Get(server.URL + "/prime")
	if err != nil {
		t.Fatal(err)
	}
	if response.ProtoMajor != 1 {
		t.Fatal("initial ALPN did not select H1", response.Proto)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	response, err = client.Get(server.URL + "/effect")
	if response != nil {
		_ = response.Body.Close()
	}
	if err == nil || sideEffects.Load() != 1 || connections.Load() != 1 {
		t.Fatal("delivered H1 was replayed across transition", err, sideEffects.Load(), connections.Load())
	}
	// A subsequent explicit logical request may negotiate H2 on the new server
	// configuration. The failed side effect itself has never been replayed.
	response, err = client.Get(server.URL + "/after")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.ProtoMajor != 2 || sideEffects.Load() != 1 || connections.Load() != 2 {
		t.Fatal("subsequent actual H2 transition failed", response.Proto, sideEffects.Load(), connections.Load())
	}
}
