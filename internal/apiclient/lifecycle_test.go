package apiclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/netguard"
)

func TestExecutorCloseCancelsDrainsAndRejectsBeforeBorrowedDependencies(t *testing.T) {
	repo := testRepo(t)
	allowLocal(t, repo, "w1")
	entered, peerDone := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		io.WriteString(w, "prefix")
		w.(http.Flusher).Flush()
		close(entered)
		<-r.Context().Done()
		close(peerDone)
	}))
	defer peer.Close()
	bus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	secret := &memorySecrets{values: map[string]string{}}
	executor, e := NewExecutor(repo, secret, bus)
	if e != nil {
		t.Fatal(e)
	}
	defer executor.Close()
	executed := make(chan error, 1)
	go func() {
		_, err := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: peer.URL})
		executed <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("private peer not reached")
	}
	closed := make(chan error, 1)
	go func() { closed <- executor.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not cancel and join active execution")
	}
	select {
	case e := <-executed:
		if e == nil {
			t.Fatal("interrupted request reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("execution did not return after Close")
	}
	select {
	case <-peerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("owned outbound body remained active")
	}
	if e = repo.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	if executor.EventBus() != bus {
		t.Fatal("borrowed bus replaced")
	}
	if e = secret.Put("after-close", "private"); e != nil {
		t.Fatal(e)
	}
	// Deliberately retire the test's owned Store only after the executor joined.
	// A stale dependency error must not mask the executor's admission refusal.
	repo.store.Close()
	_, e = executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: peer.URL})
	if !errors.Is(e, ErrExecutorClosed) {
		t.Fatal("post-close work touched borrowed dependencies", e)
	}
	if e = executor.Close(); e != nil {
		t.Fatal("Close not idempotent", e)
	}
}
func TestExecutorCloseReleasesIdleConnectionsAndOwnedCaches(t *testing.T) {
	repo := testRepo(t)
	allowLocal(t, repo, "w1")
	var idle, retired atomic.Int32
	peer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "private", Value: "fixture", Path: "/"})
		io.WriteString(w, "private response")
	}))
	peer.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateIdle {
			idle.Add(1)
		}
		if s == http.StateClosed {
			retired.Add(1)
		}
	}
	peer.Start()
	defer peer.Close()
	executor := newTestExecutor(t, repo, &memorySecrets{values: map[string]string{}})
	if _, e := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: peer.URL}); e != nil {
		t.Fatal(e)
	}
	if idle.Load() == 0 {
		t.Fatal("request did not leave pooled connection")
	}
	if e := executor.Close(); e != nil {
		t.Fatal(e)
	}
	deadline := time.After(3 * time.Second)
	for retired.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("Close retained idle connection")
		case <-time.After(time.Millisecond):
		}
	}
	executor.mu.Lock()
	defer executor.mu.Unlock()
	if len(executor.clients) != 0 || len(executor.jars) != 0 || len(executor.bodies) != 0 || executor.bodyBytes != 0 {
		t.Fatal("Close retained owned cache", len(executor.clients), len(executor.jars), len(executor.bodies), executor.bodyBytes)
	}
}
func TestExecutorOptionsBorrowsExactGuardAndRetainsDefault(t *testing.T) {
	repo := testRepo(t)
	bus, e := events.NewBus(4)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	secret := &memorySecrets{values: map[string]string{}}
	guard := &netguard.Guard{}
	actual, e := NewExecutorWithOptions(repo, secret, bus, ExecutorOptions{Guard: guard})
	if e != nil {
		t.Fatal(e)
	}
	defer actual.Close()
	if actual.guard != guard {
		t.Fatal("replaced shared guard")
	}
	legacy, e := NewExecutor(repo, secret, bus)
	if e != nil {
		t.Fatal(e)
	}
	defer legacy.Close()
	if legacy.guard == nil {
		t.Fatal("old constructor lost actual default guard")
	}
}
