package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/auth"
	"otto/internal/config"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
)

func TestMCPBootSameEventsBridgeAndOptionalSessionInjection(t *testing.T) {
	f := newMCPFoundationFixture(t)
	f.foundation.Close()
	router := newRouter()
	tokens := auth.New(f.store)
	boot, err := composeMCPBoot(context.Background(), router, f.store, tokens, BootOptions{Home: func() (string, bool) { return f.home, true }, Environment: []string{"HOME=/ambient/ignored"}})
	if err != nil {
		t.Fatal(err)
	}
	defer boot.Close()
	if boot.sessionMCP != nil || boot.options.sessionMCP != nil {
		t.Fatal("unconfigured helper falsely available")
	}
	if boot.bus == nil || boot.sockets == nil || boot.foundation == nil {
		t.Fatal("missing actual premanager dependency")
	}
	f.row(t, `{}`)
	if _, err = boot.foundation.restoreSessions(context.Background(), f.manager); err != nil {
		t.Fatal(err)
	}
	token, _, err := tokens.IssueAPIToken(context.Background(), "foundation-owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := httptest.NewServer(router)
	defer peer.Close()
	dialer := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(peer.URL, "http")+"/ws/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if err = conn.WriteJSON(map[string]any{"type": "hello", "client_id": "boot-owned", "window_id": "main", "pane": "main"}); err != nil {
		t.Fatal(err)
	}
	var ack map[string]any
	if err = conn.ReadJSON(&ack); err != nil {
		t.Fatal(err)
	}
	restore, _ := ack["boot_restore"].(map[string]any)
	if ack["boot_id"] != processBootID || restore["suspended"] != float64(1) || !boot.foundation.bridge.UserHasDocs("foundation-owner") {
		t.Fatal("events registered a different bridge or fake recovery metadata")
	}
	request := httptest.NewRecorder()
	router.ServeHTTP(request, httptest.NewRequest("HEAD", "/ws/events", nil))
	if request.Code != http.StatusMethodNotAllowed {
		t.Fatalf("source HEAD upgrade status %d", request.Code)
	}
	boot.Close()
	boot.Close()
	if _, err = boot.bus.Publish(events.McpApprovalChanged{Status: "fixture"}); !errors.Is(err, events.ErrClosed) {
		t.Fatal("owner did not close owned bus", err)
	}
}

func TestMCPBootCapturesExplicitHelperAndOwnsServiceFailureCleanup(t *testing.T) {
	f := newMCPFoundationFixture(t)
	f.foundation.Close()
	binary := filepath.Join(t.TempDir(), "trusted-fixture-not-executed")
	if err := os.WriteFile(binary, []byte("constructor-only fixture; never execute\n"), 0700); err != nil {
		t.Fatal(err)
	}
	environment := []string{"HOME=/wrong", "PATH=/captured/only"}
	options := BootOptions{MCPToolsBinary: binary, Environment: environment, Home: func() (string, bool) { return f.home, true }, Secrets: secrets.NewFileStore(t.TempDir()), apiOrigin: "http://127.0.0.1:43210"}
	boot, err := composeMCPBoot(context.Background(), newRouter(), f.store, auth.New(f.store), options)
	if err != nil {
		t.Fatal(err)
	}
	if boot.sessionMCP == nil || boot.options.sessionMCP != boot.sessionMCP || boot.launchers != boot.sessionMCP.Launchers() {
		t.Fatal("actual session service not handed to manager options")
	}
	environment[1] = "PATH=/mutated"
	if boot.options.Environment[1] != "PATH=/captured/only" {
		t.Fatal("borrowed environment mutated boot facts")
	}
	if got, ok := boot.options.Home(); !ok || got != f.home {
		t.Fatal("captured HOME missing")
	}
	boot.Close()
	if _, err = boot.sessionMCP.Prepare(context.Background(), sessionmodel.Session{}, nil); err == nil {
		t.Fatal("session service accepted work after owner close")
	}
	bad := options
	bad.MCPToolsBinary = "untrusted-path-name"
	router := newRouter()
	if failed, err := composeMCPBoot(context.Background(), router, f.store, auth.New(f.store), bad); err == nil {
		failed.Close()
		t.Fatal("PATH helper discovery accepted")
	}
	for _, route := range router.Routes() {
		if route.Path == "/ws/events" {
			t.Fatal("failed boot published event route")
		}
	}
	// A failed owned construction revoked its scope rather than retaining an
	// unreachable callback owner that would block the next app on this Store.
	retry, err := composeMCPBoot(context.Background(), newRouter(), f.store, auth.New(f.store), BootOptions{Home: options.Home, Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	retry.Close()
}

func TestMCPBootSessionManagerUsesSharedTokenAuthority(t *testing.T) {
	f := newMCPFoundationFixture(t)
	f.foundation.Close()
	tokens := auth.New(f.store)
	router := newRouter()
	boot, err := composeMCPBoot(context.Background(), router, f.store, tokens, BootOptions{Home: func() (string, bool) { return f.home, true }, Environment: []string{}, apiOrigin: "http://127.0.0.1:43210"})
	if err != nil {
		t.Fatal(err)
	}
	defer boot.Close()
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager, stop, err := mountSessions(context.Background(), router, f.store, tokens, authRoutePolicy{}, registry, boot.bus, boot.options)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	row := f.row(t, `{}`)
	token, _, err := tokens.IssueSessionAPIToken(context.Background(), "foundation-owner", row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tokens.Authenticate(context.Background(), token); err != nil {
		t.Fatal(err)
	}
	if _, err = boot.foundation.restoreSessions(context.Background(), manager); err != nil {
		t.Fatal(err)
	}
	if _, err = tokens.Authenticate(context.Background(), token); err == nil {
		t.Fatal("manager restore did not use shared actual Auth for orphan credential sweep")
	}
}

func TestMCPBootOptionsCloneCapturedEnvironment(t *testing.T) {
	environment := []string{"PATH=/private/original"}
	server, err := NewWithOptions(config.Config{DataDir: t.TempDir()}, BootOptions{Environment: environment})
	if err != nil {
		t.Fatal(err)
	}
	environment[0] = "PATH=/later"
	if server.options.Environment[0] != "PATH=/private/original" {
		t.Fatal("Server retained caller environment slice")
	}
}

func TestMCPBootValidationProfileDoesNotCreateLauncherArtifacts(t *testing.T) {
	f := newMCPFoundationFixture(t)
	f.foundation.Close()
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private validation fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "trusted-constructor-only")
	if err := os.WriteFile(binary, []byte("not executed"), 0700); err != nil {
		t.Fatal(err)
	}
	options := BootOptions{MCPToolsBinary: binary, Environment: []string{}, Home: func() (string, bool) { return f.home, true }, Secrets: secrets.NewFileStore(t.TempDir()), apiOrigin: "http://127.0.0.1:43210"}
	owner, err := composeMCPBoot(context.Background(), newRouter(), f.store, auth.New(f.store), options)
	if owner != nil || err == nil || !strings.Contains(err.Error(), "validation-only") {
		if owner != nil {
			owner.Close()
		}
		t.Fatal("validation-only service activated", err)
	}
	if _, err = os.Stat(filepath.Join(dir, "mcp-launchers")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("validation-only boot created launcher artifacts", err)
	}
}
