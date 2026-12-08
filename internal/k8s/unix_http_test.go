package k8s

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func privateUnixHTTP(t *testing.T, handler http.Handler) (*unixHTTPClient, *http.Server, *atomic.Int32) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ok8s-wire-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	count := &atomic.Int32{}
	server := &http.Server{Handler: handler, ConnState: func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			count.Add(1)
		}
	}}
	done := make(chan struct{})
	go func() { defer close(done); server.Serve(listener) }()
	client := newUnixHTTPClient(socket)
	t.Cleanup(func() { client.CloseIdleConnections(); server.Close(); <-done })
	return client, server, count
}
func readUnixFixture(t *testing.T, c *unixHTTPClient, path string) {
	t.Helper()
	req, err := http.NewRequest("GET", "http://localhost"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(raw) != "ok" {
		t.Fatal(string(raw), err)
	}
}
func TestUnixHTTPPoolReusesAndRetiresClosedIdleConnections(t *testing.T) {
	c, s, count := privateUnixHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	readUnixFixture(t, c, "/one")
	readUnixFixture(t, c, "/two")
	if count.Load() != 1 {
		t.Fatal("fully read response did not reuse connection", count.Load())
	}
	s.SetKeepAlivesEnabled(false)
	s.SetKeepAlivesEnabled(true)
	// Join the actual idle EOF watcher before the next request, equivalent to
	// hyper sender.ready discovering that an idle peer has closed.
	c.mu.Lock()
	idle := c.idle[0]
	c.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for len(idle.idleDone) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(idle.idleDone) == 0 {
		t.Fatal("idle watcher did not observe server close")
	}
	readUnixFixture(t, c, "/three")
	if count.Load() != 2 {
		t.Fatal("closed idle socket not replaced", count.Load())
	}
}
func TestUnixHTTPCloseCancelsAndJoinsActiveBody(t *testing.T) {
	entered := make(chan struct{})
	c, _, _ := privateUnixHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(entered)
		<-r.Context().Done()
	}))
	req, _ := http.NewRequestWithContext(context.Background(), "GET", "http://localhost/blocked", nil)
	resp, err := c.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	readDone := make(chan error, 1)
	go func() { _, e := io.ReadAll(resp.Body); readDone <- e }()
	closed := make(chan struct{})
	go func() { c.CloseIdleConnections(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not join active body")
	}
	select {
	case e := <-readDone:
		if e == nil {
			t.Fatal("incomplete response became success")
		}
	case <-time.After(time.Second):
		t.Fatal("read did not stop")
	}
	resp.Body.Close()
	if _, err = c.RoundTrip(req); err == nil {
		t.Fatal("closed client admitted request")
	}
}
