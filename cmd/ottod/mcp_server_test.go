package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/mcpstdio"
)

func mcpServerFixtureOptions(t *testing.T, env map[string]string, stderr io.Writer) mcpstdio.Options {
	t.Helper()
	return mcpstdio.Options{
		LookupEnv: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
		ReadFile: func(path string) ([]byte, error) {
			t.Errorf("unexpected source file read %q", path)
			return nil, errors.New("unexpected file")
		},
		FallbackBase: func() (string, error) {
			t.Error("unexpected configuration fallback")
			return "", errors.New("unexpected fallback")
		},
		Version: "fixture-exact-version", HTTPClient: mcpstdio.NewHTTPClient, Stderr: stderr,
	}
}

func mcpServerBorrowed(input io.Reader, output io.Writer) mcpServerIO {
	return mcpServerIO{Reader: input, Writer: output,
		InterruptRead: func() error { return nil }, InterruptWrite: func() error { return nil }}
}

func TestMCPServerCommandMissingTokenPrecedesConfigFilesAndInput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	options := mcpServerFixtureOptions(t, map[string]string{}, &stderr)
	options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		t.Fatal("constructed HTTP client before token")
		return nil, nil, nil
	}
	input := readerFunc(func([]byte) (int, error) { t.Fatal("read stdin before token"); return 0, io.EOF })
	if code := runMCPServer(context.Background(), []string{"mcp-server", "--config", "/never/read"}, mcpServerBorrowed(input, &stdout), options); code != 1 {
		t.Fatalf("code=%d", code)
	}
	want := "ottod mcp-server: OTTO_API_TOKEN not set (mint a restricted MCP token in the MCP Control Plane → Otto Server tab)\n"
	if stderr.String() != want || stdout.Len() != 0 {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

type mcpServerFixtureTransport http.HandlerFunc

func (handler mcpServerFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	recorder := httptest.NewRecorder()
	http.HandlerFunc(handler).ServeHTTP(recorder, r)
	return recorder.Result(), nil
}

func TestMCPServerCommandActualHTTPVersionProfilesAndEOF(t *testing.T) {
	var calls atomic.Int32
	peer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-only-token" {
			t.Error("missing actual bearer")
		}
		switch r.URL.Path {
		case "/api/v1/mcp/http":
			if r.Method != http.MethodPost || r.URL.RawQuery != "profile=database,issues" {
				t.Errorf("list profile=%q, method=%s", r.URL.RawQuery, r.Method)
			}
			var list struct {
				ID     string `json:"id"`
				Method string `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&list); err != nil || list.ID != "stdio-tools-list" || list.Method != "tools/list" {
				t.Error("wrong outward metadata request")
			}
			io.WriteString(w, `{"jsonrpc":"2.0","id":"stdio-tools-list","result":{"tools":[]}}`)
		case "/api/v1/mcp/otto-server/enabled":
			if r.Method != http.MethodGet || r.URL.RawQuery != "profiles=database,issues" {
				t.Errorf("invoke profile=%q, method=%s", r.URL.RawQuery, r.Method)
			}
			io.WriteString(w, `{"enabled":[],"profile":{"ids":["database","issues"],"label":"Fixture","profiles":[{"id":"database","name":"Fixture","include_tools":["list_repos"]}]}}`)
		case "/api/v1/mcp/otto-tools/invoke":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["tool"] != "otto.list_repos" || body["profile"] != "database,issues" {
				t.Error("wrong actual governed request")
			}
			io.WriteString(w, `{"decision":"allowed","executed":true,"fixture":7}`)
		default:
			t.Errorf("unexpected route %q", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	var stdout, stderr bytes.Buffer
	options := mcpServerFixtureOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture-only-token", "OTTO_MCP_BASE": "http://fixture.invalid", "OTTO_MCP_PROFILE": "wrong"}, &stderr)
	options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		return &http.Client{Transport: mcpServerFixtureTransport(peer)}, func() {}, nil
	}
	input := strings.NewReader("{\"id\":1,\"method\":\"initialize\"}\n{\"id\":2,\"method\":\"tools/list\"}\n{\"method\":\"tools/call\",\"params\":{\"name\":\"otto.list_repos\"}}\n{\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"otto.list_repos\",\"arguments\":{}}}\n")
	if code := runMCPServer(context.Background(), []string{"mcp-server", "--profile=database, issues"}, mcpServerBorrowed(input, &stdout), options); code != 0 {
		t.Fatalf("code=%d diagnostic=%s", code, &stderr)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"version":"fixture-exact-version"`) || !strings.Contains(lines[1], `"tools":[]`) || !strings.Contains(lines[2], `"isError":false`) {
		t.Fatalf("protocol=%s", &stdout)
	}
	if stderr.Len() != 0 || calls.Load() != 3 {
		t.Fatalf("diagnostic=%s calls=%d", &stderr, calls.Load())
	}
}

func TestMCPServerCommandLazyFallbackAndOwnedClientClose(t *testing.T) {
	var stdout, stderr bytes.Buffer
	var fallback, closed int
	options := mcpServerFixtureOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture-token", "OTTO_MCP_BASE": "  "}, &stderr)
	options.FallbackBase = func() (string, error) { fallback++; return "http://127.0.0.1:1", nil }
	options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		return &http.Client{}, func() { closed++ }, nil
	}
	if code := runMCPServer(context.Background(), []string{"mcp-server"}, mcpServerBorrowed(strings.NewReader(""), &stdout), options); code != 0 || fallback != 1 || closed != 1 {
		t.Fatalf("code=%d fallback=%d closed=%d diagnostic=%s", code, fallback, closed, &stderr)
	}
}

func TestMCPServerCommandSourceFailureExitAndPrefix(t *testing.T) {
	for _, test := range []struct{ name, input, diagnostic string }{
		{"profile", "", "invalid MCP profile id"},
		{"utf8", string([]byte{0xff, '\n'}), "read stdin: stream did not contain valid UTF-8"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			options := mcpServerFixtureOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture-token", "OTTO_MCP_BASE": "http://127.0.0.1:1"}, &stderr)
			args := []string{"mcp-server"}
			if test.name == "profile" {
				args = append(args, "--profile=not.valid")
			}
			if code := runMCPServer(context.Background(), args, mcpServerBorrowed(strings.NewReader(test.input), &stdout), options); code != 1 {
				t.Fatalf("code=%d", code)
			}
			if !strings.HasPrefix(stderr.String(), "ottod mcp-server: ") || !strings.Contains(stderr.String(), test.diagnostic) || stdout.Len() != 0 {
				t.Fatalf("stdout=%q stderr=%q", &stdout, &stderr)
			}
		})
	}
}

func TestMCPServerCommandCancelUnblocksOwnedReadAndJoinsCallbacks(t *testing.T) {
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	defer input.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, release, readStarted, returned := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan int, 1)
	var stdout, stderr bytes.Buffer
	var writeInterrupted atomic.Bool
	options := mcpServerFixtureOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture", "OTTO_MCP_BASE": "http://127.0.0.1:1"}, &stderr)
	streams := mcpServerIO{Reader: readerFunc(func(p []byte) (int, error) { close(readStarted); return input.Read(p) }), Writer: &stdout, InterruptRead: func() error {
		close(entered)
		err := input.CloseWithError(context.Canceled)
		<-release
		return err
	}, InterruptWrite: func() error { writeInterrupted.Store(true); return nil }}
	go func() { returned <- runMCPServer(ctx, []string{"mcp-server"}, streams, options) }()
	select {
	case <-readStarted:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("protocol read not started")
	}
	cancel()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("read not interrupted")
	}
	select {
	case <-returned:
		t.Fatal("returned before owned callback joined")
	default:
	}
	close(release)
	select {
	case code := <-returned:
		if code != 1 || !writeInterrupted.Load() {
			t.Fatalf("code=%d writer callback=%v", code, writeInterrupted.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper did not join")
	}
}

func TestMCPServerCommandCancelUnblocksOwnedWrite(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr bytes.Buffer
	options := mcpServerFixtureOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture", "OTTO_MCP_BASE": "http://127.0.0.1:1"}, &stderr)
	returned := make(chan int, 1)
	streams := mcpServerIO{Reader: strings.NewReader("{\"id\":1,\"method\":\"ping\"}\n"), Writer: writer,
		InterruptRead: func() error { return nil }, InterruptWrite: func() error { return writer.CloseWithError(context.Canceled) }}
	go func() { returned <- runMCPServer(ctx, []string{"mcp-server"}, streams, options) }()
	// The synchronous pipe write cannot finish without our reader. Seeing one
	// byte proves the actual protocol writer is active before cancellation.
	firstByte := make(chan error, 1)
	go func() {
		var first [1]byte
		_, err := reader.Read(first[:])
		firstByte <- err
	}()
	select {
	case err := <-firstByte:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		reader.Close()
		<-firstByte // Join the owned observation reader even on fixture failure.
		t.Fatal("protocol writer not active")
	}
	cancel()
	select {
	case code := <-returned:
		if code != 1 {
			t.Fatalf("code=%d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("protocol writer remained blocked")
	}
}

func TestMCPServerCommandNormalEOFDoesNotInterruptBorrowedHandles(t *testing.T) {
	var stdout, stderr bytes.Buffer
	options := mcpServerFixtureOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture", "OTTO_MCP_BASE": "http://127.0.0.1:1"}, &stderr)
	streams := mcpServerIO{Reader: strings.NewReader(""), Writer: &stdout,
		InterruptRead:  func() error { t.Error("closed borrowed input on EOF"); return nil },
		InterruptWrite: func() error { t.Error("closed borrowed output on EOF"); return nil }}
	if code := runMCPServer(context.Background(), []string{"mcp-server"}, streams, options); code != 0 {
		t.Fatalf("code=%d", code)
	}
}

func TestMCPServerCommandNonmatchingDispatchNeverLoadsProfile(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "never-create")
	t.Setenv("OTTO_DATA_DIR", profile)
	for _, args := range [][]string{nil, {"daemon", "mcp-server"}, {"--mcp-server"}} {
		if _, handled := dispatchMCPServer(args); handled {
			t.Fatalf("intercepted %q", args)
		}
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("profile touched: %v", err)
	}
}
