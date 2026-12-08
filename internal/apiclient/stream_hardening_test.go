package apiclient

import (
	"context"
	"errors"
	"net/netip"
	"otto/internal/events"
	"otto/internal/netguard"
	"strings"
	"testing"
)

type fixedStreamResolver struct {
	addrs []netip.Addr
	err   error
}

func (r fixedStreamResolver) LookupNetIP(_ context.Context, _, _ string) ([]netip.Addr, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.addrs, nil
}

func TestStreamAllowLocalBlocksMetadataDaemonPortAndDisallowedSchemes(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})

	for _, target := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://[fe80::1]/meta",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://127.0.0.1:7700/api/v1/workspaces",
		"http://localhost:7700/api/v1/workspaces",
		"file:///etc/passwd",
	} {
		p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "GET", URL: target})
		if p != nil {
			p.Close()
		}
		if err == nil {
			t.Errorf("allow_local SSE unexpectedly allowed %s", target)
		}
	}

	for _, target := range []string{
		"ws://169.254.169.254/latest/meta-data/",
		"ws://[fe80::1]/socket",
		"ws://[fd00:ec2::254]/socket",
		"ws://[::ffff:169.254.169.254]/socket",
		"ws://metadata.google.internal/socket",
		"ws://127.0.0.1:7700/ws/events",
		"ws://localhost:7700/ws/events",
		"file:///etc/passwd",
	} {
		p, err := e.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "GET", URL: target})
		if p != nil {
			p.Close()
		}
		if err == nil {
			t.Errorf("allow_local WebSocket prepare unexpectedly allowed %s", target)
		}
	}

	// Non-WS HTTP scheme must be refused by OpenWebSocket even under allow_local.
	p, err := e.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "GET", URL: "http://127.0.0.1:1/not-ws"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c, err := p.OpenWebSocket()
	if c != nil {
		c.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "blocked url scheme") {
		t.Fatalf("expected blocked url scheme for http:// on OpenWebSocket, got %v", err)
	}

	// Hostname resolving to cloud-metadata IP under allow_local must be blocked before dial.
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	metaExec, err := NewExecutorWithOptions(r, &memorySecrets{values: map[string]string{}}, bus, ExecutorOptions{
		Guard: &netguard.Guard{Resolver: fixedStreamResolver{addrs: []netip.Addr{netip.MustParseAddr("169.254.169.254")}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer metaExec.Close()
	p2, err := metaExec.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "GET", URL: "ws://rebind.example.test/ws"})
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	c2, err := p2.OpenWebSocket()
	if c2 != nil {
		c2.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "cloud-metadata") {
		t.Fatalf("expected cloud-metadata block for DNS rebind in allow_local WebSocket, got %v", err)
	}
}

func TestStreamPostPrepareErrorsScrubStoredSecrets(t *testing.T) {
	const hostSecret = "secret-stream-host-9981"
	const keySecret = "secret-stream-apikey-7742"
	r := testRepo(t)
	allowLocal(t, r, "w1")
	store := &memorySecrets{values: map[string]string{}}
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewExecutorWithOptions(r, store, bus, ExecutorOptions{
		Guard: &netguard.Guard{Resolver: fixedStreamResolver{err: errors.New("lookup " + hostSecret + ".invalid: " + keySecret)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	keys := []string{"secret_host"}
	env, err := r.SaveEnvironment(context.Background(), "w1", "", UpsertEnvironment{
		Name:         "Stream Secret Env",
		Variables:    map[string]any{},
		SecretKeys:   &keys,
		SecretValues: map[string]string{"secret_host": hostSecret},
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := r.SaveSecureRequest(context.Background(), "w1", "", UpsertRequest{
		Name:   "Saved WS",
		Method: "GET",
		URL:    "ws://{{secret_host}}.invalid/events",
		Auth:   map[string]any{"type": "api_key", "in": "query", "key": "api_key", "value": keySecret},
	}, store)
	if err != nil {
		t.Fatal(err)
	}

	p, err := e.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{
		Method:        "GET",
		URL:           saved.URL,
		Auth:          saved.Auth,
		EnvironmentID: &env.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c, err := p.OpenWebSocket()
	if c != nil {
		c.Close()
	}
	if err == nil {
		t.Fatal("expected DNS failure")
	}
	if strings.Contains(err.Error(), hostSecret) || strings.Contains(err.Error(), keySecret) {
		t.Fatalf("OpenWebSocket error leaked secret: %q", err.Error())
	}
	if !strings.Contains(err.Error(), SecretMask) {
		t.Fatalf("expected scrubbed error containing %q, got %q", SecretMask, err.Error())
	}
}
