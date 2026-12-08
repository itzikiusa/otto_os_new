package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/plugins/protocol"
	"otto/internal/plugins/supervisor"
	"otto/internal/state"
)

func TestRunComposesActualPluginRegistryCapabilitiesAndHostAuth(t *testing.T) {
	cfg := testConfig(t)
	store, e := state.Open(context.Background(), cfg.DBPath())
	if e != nil {
		t.Fatal(e)
	}
	root, e := identity.New(store).Create(context.Background(), "plugin-root", "unused", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	token, e := auth.New(store).Issue(context.Background(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = supervisor.NewSQLiteRegistry(store.Reader, store.Writer).Upsert(context.Background(), protocol.Record{Slug: "owned-fixture", Name: "Owned Fixture", Version: "1", Source: t.TempDir(), Exec: []string{"does-not-exist-owned-fixture"}, Enabled: true, Token: "fixture-plugin-token", Health: "/health", InstalledAt: "2026-01-01T00:00:00Z"})
	if e != nil {
		t.Fatal(e)
	}
	// Source Upsert intentionally disables an installed/reinstalled record;
	// a copied enabled row requires a separate actual SetEnabled commit.
	if e = supervisor.NewSQLiteRegistry(store.Reader, store.Writer).SetEnabled(context.Background(), "owned-fixture", true); e != nil {
		t.Fatal(e)
	}
	if e = store.Close(); e != nil {
		t.Fatal(e)
	}
	server, e := NewWithOptions(cfg, privateFixtureBootOptions(t))
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx) }()
	select {
	case <-server.Ready():
	case e := <-done:
		cancel()
		t.Fatal(e)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("plugin composition boot timeout")
	}
	defer stop(t, cancel, done)
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	get := func(path, bearer string, want int) []byte {
		t.Helper()
		r, _ := http.NewRequest("GET", "http://"+server.Address()+path, nil)
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		response, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		if response.StatusCode != want {
			t.Fatalf("%s %d want%d: %s", path, response.StatusCode, want, body)
		}
		return body
	}
	raw := get("/api/v1/auth/capabilities", token, 200)
	var capabilities struct {
		Capabilities map[string]string `json:"capabilities"`
	}
	if e = json.Unmarshal(raw, &capabilities); e != nil {
		t.Fatal(e)
	}
	if capabilities.Capabilities["owned-fixture"] != "admin" || capabilities.Capabilities["agents"] != "admin" {
		t.Fatal(string(raw))
	}
	raw = get("/api/v1/plugin-admin", token, 200)
	var installed []protocol.AdminRecord
	if e = json.Unmarshal(raw, &installed); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(raw), "owned-fixture") || len(installed) != 1 || !installed[0].Enabled || installed[0].Running || installed[0].LastError != nil {
		t.Fatal("registry row missing or development boot autostarted copied entry", string(raw))
	}
	get("/api/v1/plugin-host/repos", "", 401)
	get("/api/v1/plugin-host/repos", "fixture-plugin-token", 200)
	get("/api/v1/plugins", token, 200)
	get("/api/v1/plugin-admin", "", 401)
}
