package daemon

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/state"
)

func TestRunFilesystemProtectsActualSelectedLogDirWithoutWorkspaceFence(t *testing.T) {
	cfg := testConfig(t)
	logPath := filepath.Join(cfg.LogDir, "ottod.log")
	if e := os.WriteFile(logPath, []byte("synthetic private daemon log"), 0600); e != nil {
		t.Fatal(e)
	}
	publicPath := filepath.Join(t.TempDir(), "notes.txt")
	if e := os.WriteFile(publicPath, []byte("synthetic public document"), 0600); e != nil {
		t.Fatal(e)
	}
	store, e := state.Open(context.Background(), cfg.DBPath())
	if e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(store).Create(context.Background(), "log-reader", "unused", "Reader", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(store).SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	token, e := auth.New(store).Issue(context.Background(), user.ID)
	if e != nil {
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
		t.Fatal("boot timeout")
	}
	defer stop(t, cancel, done)
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		path   string
		status int
	}{{logPath, 403}, {publicPath, 200}} {
		r, _ := http.NewRequest("GET", "http://"+server.Address()+"/api/v1/fs/read?path="+url.QueryEscape(tc.path), nil)
		r.Header.Set("Authorization", "Bearer "+token)
		response, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("%s HTTP%d want%d: %s", tc.path, response.StatusCode, tc.status, body)
		}
	}
}
