package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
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

func mcpToolsFixtureOptions(t *testing.T, env map[string]string, stderr io.Writer) mcpstdio.Options {
	t.Helper()
	return mcpstdio.Options{LookupEnv: func(key string) (string, bool) { v, ok := env[key]; return v, ok }, ReadFile: func(string) ([]byte, error) {
		t.Error("unexpected file lookup")
		return nil, errors.New("unexpected file")
	}, FallbackBase: func() (string, error) {
		t.Error("unexpected profile/config fallback")
		return "", errors.New("unexpected fallback")
	}, Version: "fixture-version", HTTPClient: func(context.Context) (*http.Client, func(), error) { return &http.Client{}, func() {}, nil }, Stderr: stderr}
}
func mcpToolsBorrowed(input io.Reader, output io.Writer) mcpToolsIO {
	return mcpToolsIO{Reader: input, Writer: output, InterruptRead: func() error { return nil }, InterruptWrite: func() error { return nil }}
}
func TestMCPToolsCommandCredentialsBeforeConfigProfileOrInput(t *testing.T) {
	var output, diagnostics bytes.Buffer
	o := mcpToolsFixtureOptions(t, nil, &diagnostics)
	o.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		t.Fatal("client created before credentials")
		return nil, nil, nil
	}
	input := readerFunc(func([]byte) (int, error) { t.Fatal("input read before credentials"); return 0, io.EOF })
	if code := runMCPTools(context.Background(), []string{"mcp-tools", "--profile=invalid.profile"}, mcpToolsBorrowed(input, &output), o); code != 1 {
		t.Fatal(code)
	}
	want := "ottod mcp-tools: no OTTO_MCP_TOKEN and no --config/OTTO_MCP_CONFIG creds file (the first-party tools require a per-session token)\n"
	if diagnostics.String() != want || output.Len() != 0 {
		t.Fatal("source credential diagnostic/exit ordering changed")
	}
}
func TestMCPToolsCommandActualFileCredentialsAndHTTPNoAmbientMerge(t *testing.T) {
	var calls, closed atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic-file-token" || r.Header.Get("X-Otto-Session") != "file-session" {
			t.Error("file identity merged with ambient env")
		}
		switch r.URL.Path {
		case "/api/v1/mcp/otto-tools/invoke":
			raw, err := io.ReadAll(r.Body)
			if err != nil || r.Method != http.MethodPost || string(raw) != `{"tool":"otto.get_usage_summary","arguments":{},"wait_seconds":15}` {
				t.Errorf("actual command lost governed native request: method=%s body=%s err=%v", r.Method, raw, err)
			}
			io.WriteString(w, `{"decision":"allowed","executed":true,"is_error":false,"content":{"usage":1}}`)
		case "/api/v1/mcp/tool-calls":
			if r.Method != http.MethodPost {
				t.Error("native audit method changed", r.Method)
			}
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Error(err)
			}
			w.WriteHeader(204)
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	var output, diagnostics bytes.Buffer
	o := mcpToolsFixtureOptions(t, map[string]string{"OTTO_SESSION_ID": "ambient", "OTTO_MCP_BASE": "http://127.0.0.1:1"}, &diagnostics)
	o.ReadFile = func(path string) ([]byte, error) {
		if path != "/owned-fixture/credentials" {
			t.Error("config flag path changed")
		}
		return []byte(`{"token":"synthetic-file-token","base":"` + peer.URL + `","session_id":"file-session","workspace_id":"file-workspace"}`), nil
	}
	o.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		return peer.Client(), func() { peer.Client().CloseIdleConnections(); closed.Add(1) }, nil
	}
	input := strings.NewReader("{\"id\":1,\"method\":\"initialize\"}\n{\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"otto_usage_summary\"}}\n")
	if code := runMCPTools(context.Background(), []string{"mcp-tools", "--config=/owned-fixture/credentials"}, mcpToolsBorrowed(input, &output), o); code != 0 {
		t.Fatalf("exit%d diagnostic%s", code, &diagnostics)
	}
	if calls.Load() != 2 || closed.Load() != 1 || diagnostics.Len() != 0 || !strings.Contains(output.String(), `"version":"fixture-version"`) || !strings.Contains(output.String(), `"isError":false`) {
		t.Fatal("actual helper adapter result/lifetime differs")
	}
	// A successful envelope must preserve its native business payload, rather
	// than satisfying isError:false with nil content or an unwrapped envelope.
	decoder := json.NewDecoder(strings.NewReader(output.String()))
	nativeReplies := 0
	for {
		var frame struct {
			ID     json.RawMessage `json:"id"`
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := decoder.Decode(&frame); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if string(frame.ID) != "2" {
			continue
		}
		nativeReplies++
		if len(frame.Result.Content) != 1 {
			t.Fatal("actual native result content changed", output.String())
		}
		var usage struct {
			Usage int `json:"usage"`
		}
		if err := json.Unmarshal([]byte(frame.Result.Content[0].Text), &usage); err != nil || usage.Usage != 1 {
			t.Fatal("governed native business reply was lost", output.String(), err)
		}
	}
	if nativeReplies != 1 {
		t.Fatal("native command reply count changed", nativeReplies)
	}
}
func TestMCPToolsCommandOwnedCancelJoin(t *testing.T) {
	input, send := io.Pipe()
	defer input.Close()
	defer send.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, callbackEntered, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var output, diagnostics bytes.Buffer
	o := mcpToolsFixtureOptions(t, map[string]string{"OTTO_MCP_TOKEN": "fixture", "OTTO_MCP_BASE": "http://127.0.0.1:1"}, &diagnostics)
	streams := mcpToolsIO{Reader: readerFunc(func(p []byte) (int, error) { close(started); return input.Read(p) }), Writer: &output, InterruptRead: func() error {
		close(callbackEntered)
		err := input.CloseWithError(context.Canceled)
		<-release
		return err
	}, InterruptWrite: func() error { return nil }}
	returned := make(chan int, 1)
	go func() { returned <- runMCPTools(ctx, []string{"mcp-tools"}, streams, o) }()
	<-started
	cancel()
	<-callbackEntered
	select {
	case <-returned:
		t.Fatal("adapter returned before owned interrupt joined")
	default:
	}
	close(release)
	select {
	case code := <-returned:
		if code != 1 || !strings.HasPrefix(diagnostics.String(), "ottod mcp-tools: ") {
			t.Fatal("cancel exit/prefix differs")
		}
	case <-time.After(time.Second):
		t.Fatal("adapter failed to join")
	}
}
func TestMCPToolsCommandOrdinaryEOFLeavesBorrowedHandles(t *testing.T) {
	var output, diagnostics bytes.Buffer
	o := mcpToolsFixtureOptions(t, map[string]string{"OTTO_MCP_TOKEN": "fixture"}, &diagnostics)
	var fallback int
	o.FallbackBase = func() (string, error) { fallback++; return "http://127.0.0.1:1", nil }
	streams := mcpToolsIO{Reader: strings.NewReader(""), Writer: &output, InterruptRead: func() error { t.Error("borrowed stdin closed"); return nil }, InterruptWrite: func() error { t.Error("borrowed stdout closed"); return nil }}
	if code := runMCPTools(context.Background(), []string{"mcp-tools"}, streams, o); code != 0 || fallback != 1 || diagnostics.Len() != 0 {
		t.Fatalf("EOF exit%d fallback%d", code, fallback)
	}
}
func TestMCPToolsCommandFirstArgumentOnlyNoProfileMutation(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "not-created")
	t.Setenv("OTTO_DATA_DIR", profile)
	for _, args := range [][]string{nil, {"daemon", "mcp-tools"}, {"--mcp-tools"}} {
		if _, handled := dispatchMCPTools(args); handled {
			t.Fatal("non-first argument intercepted")
		}
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatal("nonmatching dispatch touched profile")
	}
}

// Root-owned main wiring must be an actual early dispatch, before the daemon's
// signal/config/profile actor. This test intentionally stays RED until root wires.
func TestMCPToolsMainDispatchBeforeDaemonSignals(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var main *ast.FuncDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "main" {
			main = fn
		}
	}
	if main == nil {
		t.Fatal("main missing")
	}
	dispatch, signals := -1, -1
	for i, statement := range main.Body.List {
		ast.Inspect(statement, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == "dispatchMCPTools" {
				dispatch = i
			}
			if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
				if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == "signal" && selector.Sel.Name == "NotifyContext" {
					signals = i
				}
			}
			return true
		})
	}
	if dispatch < 0 || signals < 0 || dispatch >= signals {
		t.Fatal("main has no source mcp-tools early dispatch before daemon signal/profile boot")
	}
}
