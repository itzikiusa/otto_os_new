package apiclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Source client.rs retains an idle jar while any cached or executing client
// holds it, so jar listing and a live send cannot acquire different sessions.
func TestHTTPCookieJarRetainedByCachedAndExecutingClients(t *testing.T) {
	for _, executing := range []bool{false, true} {
		t.Run(map[bool]string{false: "cached", true: "executing"}[executing], func(t *testing.T) {
			r := testRepo(t)
			allowLocal(t, r, "w1")
			allowLocal(t, r, "w2")
			started, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.URL.Path == "/login" {
					http.SetCookie(w, &http.Cookie{Name: "session", Value: "synthetic", Path: "/"})
				}
				if q.URL.Path == "/active" {
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
					close(started)
					select {
					case <-release:
					case <-q.Context().Done():
					}
				}
				_, _ = io.WriteString(w, q.Header.Get("Cookie"))
			}))
			defer server.Close()
			e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			send := func(wid, user, path string) (Response, error) {
				return e.Execute(ctx, wid, user, ExecuteRequest{Method: "GET", URL: server.URL + path})
			}
			if _, err := send("w1", "alice", "/login"); err != nil {
				t.Fatal(err)
			}
			scope := "w1\x1falice"
			e.mu.Lock()
			original := e.jars[scope].jar
			e.mu.Unlock()
			done := make(chan error, 1)
			if executing {
				go func() { _, err := send("w1", "alice", "/active"); done <- err }()
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal("peer did not start", ctx.Err())
				}
			}
			e.mu.Lock()
			jar := e.jars[scope]
			jar.used = time.Now().Add(-13 * time.Hour)
			e.jars[scope] = jar
			if executing {
				for key, client := range e.clients {
					client.used = time.Now().Add(-11 * time.Minute)
					e.clients[key] = client
				}
			}
			e.mu.Unlock()
			if _, err := send("w2", "bob", "/trigger-sweep"); err != nil {
				t.Fatal(err)
			}
			e.mu.Lock()
			retained, exists := e.jars[scope]
			e.mu.Unlock()
			if !exists || retained.jar != original {
				t.Error("idle jar held by a live client was discarded")
			}
			if executing {
				unblock()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if _, err := send("w2", "bob", "/trigger-sweep-after-release"); err != nil {
					t.Fatal(err)
				}
				e.mu.Lock()
				_, exists = e.jars[scope]
				e.mu.Unlock()
				if exists {
					t.Error("unheld idle jar survived after executing client released it")
				}
			} else {
				// Source cached sends reuse the client-held Arc, not cookie_jar(),
				// so they do not reset that jar's lookup-idle timestamp.
				response, err := send("w1", "alice", "/echo")
				if err != nil || response.Body != "session=synthetic" {
					t.Fatal("held cached session changed", response.Body, err)
				}
				e.mu.Lock()
				for key, client := range e.clients {
					client.used = time.Now().Add(-11 * time.Minute)
					e.clients[key] = client
				}
				e.mu.Unlock()
				if _, err := send("w2", "bob", "/trigger-after-cache-expiry"); err != nil {
					t.Fatal(err)
				}
				e.mu.Lock()
				_, exists = e.jars[scope]
				e.mu.Unlock()
				if exists {
					t.Error("cached send refreshed source jar lookup lifetime")
				}
			}
		})
	}
}

func TestHTTPCancelledExecutionReleasesCookieJarLease(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	allowLocal(t, r, "w2")
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/active" {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			close(started)
			<-q.Context().Done()
		}
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/active"})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled response download succeeded")
	}
	scope := "w1\x1falice"
	e.mu.Lock()
	jar := e.jars[scope]
	jar.used = time.Now().Add(-13 * time.Hour)
	e.jars[scope] = jar
	for key, client := range e.clients {
		client.used = time.Now().Add(-11 * time.Minute)
		e.clients[key] = client
	}
	e.mu.Unlock()
	if _, err := e.Execute(context.Background(), "w2", "bob", ExecuteRequest{Method: "GET", URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	_, exists := e.jars[scope]
	e.mu.Unlock()
	if exists {
		t.Error("cancelled execution leaked its cookie jar lease")
	}
}
