package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/config"
	"otto/internal/core"
)

func testConfig(t *testing.T) config.Config {
	t.Helper()
	return config.Config{DataDir: t.TempDir(), LogDir: t.TempDir(), Port: 0, Host: "127.0.0.1"}
}

func start(t *testing.T, cfg config.Config) (*Server, context.CancelFunc, <-chan error) {
	t.Helper()
	s, err := NewWithOptions(cfg, privateFixtureBootOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("cleanup shutdown timeout")
		}
	})
	select {
	case <-s.Ready():
	case err := <-done:
		t.Fatalf("boot failed: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("boot timeout")
	}
	return s, cancel, done
}

func stop(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timeout")
	}
}

func TestRealHTTPHealthCancellationAndProfileReopen(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	s, cancel, done := start(t, cfg)
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get("http://" + s.Address() + "/api/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || string(body) != `{"ok":true}` || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("health: %d %q", response.StatusCode, body)
	}
	if _, err := os.Stat(cfg.DBPath()); err != nil {
		t.Fatal(err)
	}
	address := s.Address()
	stop(t, cancel, done)
	if c, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		c.Close()
		t.Fatal("listener survived shutdown")
	}
	_, cancel2, done2 := start(t, cfg)
	stop(t, cancel2, done2)
}

func TestProfileLockConflictsAcrossServersAndAliases(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	_, cancel, done := start(t, cfg)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(cfg.DataDir, alias); err != nil {
		t.Fatal(err)
	}
	other := cfg
	other.DataDir = alias
	s, err := New(other)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("expected profile conflict, got %v", err)
	}
	stop(t, cancel, done)
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "ottod.lock")); err != nil {
		t.Fatalf("lock inode must remain: %v", err)
	}
}

func TestLoopbackOnlyAndNewDoesNotOpenState(t *testing.T) {
	cfg := testConfig(t)
	cfg.DataDir = filepath.Join(cfg.DataDir, "not-created")
	for _, host := range []string{"0.0.0.0", "::", "192.168.1.10", "example.com"} {
		cfg.Host = host
		if _, err := New(cfg); err == nil {
			t.Fatalf("accepted non-loopback %q", host)
		}
	}
	cfg.Host = "127.0.0.1"
	if _, err := New(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Fatalf("New touched profile: %v", err)
	}
}

func TestStrictRoutesHeadAndMethodResponse(t *testing.T) {
	s, err := New(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"HEAD", "/api/v1/health", 200, ""},
		{"POST", "/api/v1/health", 405, ""},
		{"GET", "/api/v1/health/", 404, `{"code":"not_found","message":"no such route: /api/v1/health/"}`},
		{"GET", "/api/v1/HEALTH", 404, `{"code":"not_found","message":"no such route: /api/v1/HEALTH"}`},
		{"GET", "/api/v1/meta", 404, `{"code":"not_found","message":"no such route: /api/v1/meta"}`},
		{"GET", "/ws/missing", 404, `{"code":"not_found","message":"no such route: /ws/missing"}`},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, r)
			if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Location") != "" {
				t.Fatalf("response: %d %q %v", w.Code, w.Body.String(), w.Header())
			}
			if tc.method == "HEAD" && w.Header().Get("Content-Length") != "11" {
				t.Fatalf("HEAD must retain GET representation length: %v", w.Header())
			}
			if tc.status == 405 && w.Header().Get("Allow") != "GET,HEAD" {
				t.Fatal(w.Header())
			}
		})
	}
}

func TestProblemSerializer(t *testing.T) {
	w := httptest.NewRecorder()
	WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "example"})
	var p core.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if w.Code != 400 || p.Code != "invalid" || p.Message != "invalid: example" {
		t.Fatalf("%d %+v", w.Code, p)
	}
}

func TestCancelledBeforeRunHasNoSideEffects(t *testing.T) {
	cfg := testConfig(t)
	cfg.DataDir = filepath.Join(cfg.DataDir, "unused")
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Fatalf("cancelled run touched profile: %v", err)
	}
}

func TestBindFailureDoesNotCreateDatabaseAndReleasesLock(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	cfg := testConfig(t)
	cfg.Port = uint16(listener.Addr().(*net.TCPAddr).Port)
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(context.Background()); err == nil {
		t.Fatal("expected bind failure")
	}
	if _, err := os.Stat(cfg.DBPath()); !os.IsNotExist(err) {
		t.Fatalf("bind loser opened database: %v", err)
	}
	listener.Close()
	_, cancel, done := start(t, cfg)
	stop(t, cancel, done)
}

func TestSymlinkParentPathKeepsDatabaseInsideLockedProfile(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	target := filepath.Join(base, "physical", "child")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t)
	// Preserve '..' after the symlink: the OS resolves it relative to physical/child.
	cfg.DataDir = alias + "/../profile"
	_, cancel, done := start(t, cfg)
	defer stop(t, cancel, done)
	actual := filepath.Join(base, "physical", "profile")
	if _, err := os.Stat(filepath.Join(actual, "otto.db")); err != nil {
		t.Fatalf("DB outside locked profile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "profile", "otto.db")); !os.IsNotExist(err) {
		t.Fatalf("lexical path cleanup used wrong profile: %v", err)
	}
}

func TestValidationOnlyMigrationProfileNeverOpensState(t *testing.T) {
	cfg := testConfig(t)
	marker := filepath.Join(cfg.DataDir, "OTTO_MIGRATION_VALIDATION_ONLY")
	if err := os.WriteFile(marker, []byte("copied live state; not adopted"), 0600); err != nil {
		t.Fatal(err)
	}
	sentinel := []byte("not a SQLite database; must not be opened or migrated")
	if err := os.WriteFile(cfg.DBPath(), sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "validation-only") || !strings.Contains(err.Error(), "adoption") {
		t.Fatalf("expected explicit validation-only adoption refusal, got %v", err)
	}
	if strings.Contains(err.Error(), cfg.DataDir) {
		t.Fatalf("profile path leaked in migration refusal: %v", err)
	}
	if s.Address() != "" {
		t.Fatal("validation-only profile began serving")
	}
	data, err := os.ReadFile(cfg.DBPath())
	if err != nil || string(data) != string(sentinel) {
		t.Fatalf("validation-only state changed: %q %v", data, err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(cfg.DBPath() + suffix); !os.IsNotExist(err) {
			t.Fatalf("validation-only state accessed: %s %v", suffix, err)
		}
	}
	entries, err := os.ReadDir(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "otto.db" && entry.Name() != "OTTO_MIGRATION_VALIDATION_ONLY" && entry.Name() != "ottod.lock" {
			t.Fatalf("unexpected validation-only boot artifact: %s", entry.Name())
		}
	}
}
