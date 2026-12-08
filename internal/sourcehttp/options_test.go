package sourcehttp_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"otto/internal/netguard"
	"otto/internal/sourcehttp"
)

func TestOptionsRejectInvalidConfiguration(t *testing.T) {
	factory := sourcehttp.ConnectionFactory(http.DefaultTransport.(*http.Transport).Clone())
	for _, idle := range []time.Duration{0, -time.Second} {
		if _, err := sourcehttp.New(factory, sourcehttp.Options{IdleTimeout: idle}); err == nil {
			t.Fatal("invalid idle lifetime accepted", idle)
		}
		if _, err := sourcehttp.Factory(sourcehttp.Options{IdleTimeout: idle}); err == nil {
			t.Fatal("invalid guarded factory lifetime accepted", idle)
		}
	}
	if _, err := sourcehttp.New(nil, sourcehttp.Options{IdleTimeout: time.Second}); err == nil {
		t.Fatal("nil connection capability accepted")
	}
	build, err := sourcehttp.Factory(sourcehttp.Options{IdleTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest("GET", "http://synthetic.invalid", nil)
	if response, err := build(nil).RoundTrip(request); err == nil || response != nil {
		t.Fatal("guard builder nil capability did not fail closed", response, err)
	}
}

func idlePeer(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	closed := make(chan struct{})
	var once sync.Once
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			once.Do(func() { close(closed) })
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	return server.URL, closed
}

func usePool(t *testing.T, pool *sourcehttp.Pool, target string) {
	t.Helper()
	client := &http.Client{Transport: pool}
	if client.Timeout != 0 {
		t.Fatal("pool imposed a client timeout")
	}
	response, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
}

func TestOptionsAreCopiedForDirectAndGuardBuilders(t *testing.T) {
	for _, guarded := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "guard-builder"}[guarded], func(t *testing.T) {
			target, closed := idlePeer(t)
			options := sourcehttp.Options{IdleTimeout: 15 * time.Millisecond}
			factory := sourcehttp.ConnectionFactory(http.DefaultTransport.(*http.Transport).Clone())
			var pool *sourcehttp.Pool
			if guarded {
				build, err := sourcehttp.Factory(options)
				if err != nil {
					t.Fatal(err)
				}
				options.IdleTimeout = time.Hour
				var ok bool
				pool, ok = build(factory).(*sourcehttp.Pool)
				if !ok {
					t.Fatal("guard builder changed pool ownership")
				}
			} else {
				var err error
				pool, err = sourcehttp.New(factory, options)
				if err != nil {
					t.Fatal(err)
				}
				options.IdleTimeout = time.Hour
			}
			defer pool.CloseIdleConnections()
			usePool(t, pool, target)
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("later options mutation changed private idle lifetime")
			}
		})
	}
}

func TestSeparateIdleLifetimesDoNotShareConfiguration(t *testing.T) {
	fastURL, fastClosed := idlePeer(t)
	slowURL, slowClosed := idlePeer(t)
	fast, err := sourcehttp.New(sourcehttp.ConnectionFactory(http.DefaultTransport.(*http.Transport).Clone()), sourcehttp.Options{IdleTimeout: 15 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer fast.CloseIdleConnections()
	slow, err := sourcehttp.New(sourcehttp.ConnectionFactory(http.DefaultTransport.(*http.Transport).Clone()), sourcehttp.Options{IdleTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer slow.CloseIdleConnections()
	usePool(t, slow, slowURL)
	usePool(t, fast, fastURL)
	select {
	case <-fastClosed:
	case <-time.After(time.Second):
		t.Fatal("short lifetime did not expire")
	}
	select {
	case <-slowClosed:
		t.Fatal("one pool's lifetime altered another")
	default:
	}
	slow.CloseIdleConnections()
	select {
	case <-slowClosed:
	case <-time.After(time.Second):
		t.Fatal("explicit slow pool close did not join idle cleanup")
	}
}

func TestNoGlobalTimeoutAndActiveResponseSurvivesIdleTTL(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(w, "kept")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	pool, err := sourcehttp.New(netguard.NewClientConnFactory(http.DefaultTransport.(*http.Transport).Clone()), sourcehttp.Options{IdleTimeout: 15 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	response, err := (&http.Client{Transport: pool}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(60*time.Millisecond, unblock)
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || string(body) != "kept" {
		t.Fatal("idle lifetime became a request deadline", string(body), err)
	}
}
