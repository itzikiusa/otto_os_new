package httpapi

import (
	"context"
	"net"
	"net/http"
	"otto/internal/plugins/protocol"
	"otto/internal/secrets"
	"sync"
	"testing"
	"time"
)

// A barrier before an actual borrowed FileStore.Get, not a successful fake store.
type pluginHeldSecrets struct {
	secrets.SecretStore
	entered, release chan struct{}
	finished         chan string
	once             sync.Once
}

func (s *pluginHeldSecrets) Get(key string) (string, bool, error) {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	value, ok, e := s.SecretStore.Get(key)
	s.finished <- value
	return value, ok, e
}
func pluginEnabledWithoutChild(t *testing.T, f *fixture) protocol.Record {
	t.Helper()
	p, e := f.manager.Registry().Upsert(context.Background(), protocol.Record{Slug: "lifetime-fixture", Name: "Private lifetime", Source: t.TempDir(), Exec: []string{"never-launched"}, Token: "private-lifetime-token", InstalledAt: "2026-10-24T00:00:00Z"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.manager.Registry().SetEnabled(context.Background(), p.Slug, true); e != nil {
		t.Fatal(e)
	}
	return p
}

// Positive control for the actual Server.Close boundary: its listener/connection
// closure is NOT a handler/borrower join. No direct App.Close inference is used.
func TestPluginTransportCloseLeavesBorrowedSecretGetInFlight(t *testing.T) {
	f := newFixture(t)
	p := pluginEnabledWithoutChild(t, f)
	host := f.handler.(*Handler).o.Host.(*SQLHost)
	held := &pluginHeldSecrets{SecretStore: host.secrets, entered: make(chan struct{}), release: make(chan struct{}), finished: make(chan string, 1)}
	host.secrets = held
	var once sync.Once
	release := func() { once.Do(func() { close(held.release) }) }
	defer release()
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	handled := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(handled); f.handler.ServeHTTP(w, r) })}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		release()
		_ = server.Close()
		select {
		case <-handled:
		case <-time.After(3 * time.Second):
			t.Error("actual transport handler did not finish after release")
		}
	})
	request, e := http.NewRequest("GET", "http://"+listener.Addr().String()+"/api/v1/plugin-host/jira/credentials?account=jira", nil)
	if e != nil {
		t.Fatal(e)
	}
	request.Header.Set("Authorization", "Bearer "+p.Token)
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		res, _ := client.Do(request)
		if res != nil {
			res.Body.Close()
		}
	}()
	select {
	case <-held.entered:
	case <-time.After(time.Second):
		t.Fatal("actual borrowed FileStore call not entered")
	}
	if e = server.Close(); e != nil {
		t.Fatal(e)
	}
	select {
	case <-served:
	case <-time.After(time.Second):
		t.Fatal("listener did not stop")
	}
	select {
	case <-handled:
		t.Fatal("positive control unexpectedly joined blocked secret call")
	default:
	}
	// A real write after transport stop is observed by the still-pending borrowed
	// read. This is the concrete late-borrower hazard a feature Close must fence.
	if e = held.SecretStore.Put("jira-secret", "private-after-transport-stop"); e != nil {
		t.Fatal(e)
	}
	release()
	select {
	case value := <-held.finished:
		if value != "private-after-transport-stop" {
			t.Fatal("late actual FileStore read not observed")
		}
	case <-time.After(time.Second):
		t.Fatal("borrowed read did not finish")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("handler not released")
	}
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("actual client not released")
	}
}
