//go:build !otto_mcp_provider_disabled

package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func initializeFixture() map[string]any {
	return map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "private-fixture", "version": "1"}}
}
func TestHTTPClientSourceSessionReusePagingAndVersion(t *testing.T) {
	var initialized, notified, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if decoder.Decode(&request) != nil {
			http.Error(w, "badfixture", 400)
			return
		}
		method, _ := request["method"].(string)
		if method != "initialize" && (r.Header.Get("Mcp-Session-Id") != "fixture-session" || r.Header.Get("MCP-Protocol-Version") != "2025-06-18") {
			t.Errorf("negotiated headers missing for %s", method)
		}
		var result any = map[string]any{}
		switch method {
		case "initialize":
			initialized.Add(1)
			w.Header().Set("Mcp-Session-Id", "fixture-session")
			result = initializeFixture()
		case "notifications/initialized":
			notified.Add(1)
			w.WriteHeader(202)
			return
		case "tools/list":
			params := clientObject(request["params"])
			if params["cursor"] == "next" {
				result = map[string]any{"tools": []any{map[string]any{"name": "second"}}}
			} else {
				result = map[string]any{"tools": []any{map[string]any{"name": "first"}}, "nextCursor": "next"}
			}
		case "tools/call":
			calls.Add(1)
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "fixture"}}, "isError": true}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result})
	}))
	defer server.Close()
	client := NewClient(Transport{Kind: "http", URL: server.URL})
	defer client.Close()
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 2 {
		t.Fatal(tools, err)
	}
	result, err := client.CallTool(context.Background(), "synthetic", map[string]any{})
	if err != nil || !result.IsError || result.Bytes == 0 {
		t.Fatal(result, err)
	}
	if initialized.Load() != 1 || notified.Load() != 1 || calls.Load() != 1 || !client.HasLiveSession() {
		t.Fatalf("sessioncounts %d/%d/%d live=%v", initialized.Load(), notified.Load(), calls.Load(), client.HasLiveSession())
	}
	if err := client.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if initialized.Load() != 2 {
		t.Fatal("health did not prove fresh startup")
	}
}
func TestHTTPClientFreshAuthorizationAndAmbiguousWriteNeverReplayed(t *testing.T) {
	for _, mode := range []string{"deny-after-initialize", "ambiguous-response"} {
		t.Run(mode, func(t *testing.T) {
			var initialized, calls, checks atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request map[string]any
				json.NewDecoder(r.Body).Decode(&request)
				switch request["method"] {
				case "initialize":
					initialized.Add(1)
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": initializeFixture()})
				case "notifications/initialized":
					w.WriteHeader(202)
				case "tools/call":
					calls.Add(1)
					connection, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						connection.Close()
					}
				}
			}))
			defer server.Close()
			client := NewClient(Transport{Kind: "http", URL: server.URL, Headers: map[string]string{"Idempotency-Key": "synthetic-configured-header"}})
			defer client.Close()
			_, err := client.CallToolChecked(context.Background(), "synthetic-write", nil, func(context.Context) error {
				if checks.Add(1) > 1 && mode == "deny-after-initialize" {
					return errors.New("revoked during initialization")
				}
				return nil
			})
			if err == nil {
				t.Fatal("failed/denied call appeared successful")
			}
			want := int32(1)
			if mode == "deny-after-initialize" {
				want = 0
				var checked *CheckedCallError
				if !errors.As(err, &checked) || !checked.Denied {
					t.Fatalf("denial misclassified %T %v", err, err)
				}
			}
			if calls.Load() != want || initialized.Load() != 1 {
				t.Fatalf("write replay/unauthorized delivery calls=%d init=%d", calls.Load(), initialized.Load())
			}
		})
	}
}

// Real temporary stdio peer: launches this test binary directly, with only
// source base environment plus configured fixture variables, never a shell.
func TestMCPStdioPeer(t *testing.T) {
	if os.Getenv("OTTO_MCP_FIXTURE") != "1" {
		return
	}
	if trace := os.Getenv("MCP_FIXTURE_TRACE"); trace != "" {
		file, _ := os.OpenFile(trace, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if file != nil {
			fmt.Fprintln(file, os.Getpid())
			file.Close()
		}
	}
	if os.Getenv("MCP_FIXTURE_STARTUP_ERROR") != "" {
		fmt.Fprintln(os.Stderr, "fixture startup rejected synthetic-secret-token")
		os.Exit(1)
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			os.Exit(0)
		}
		var request map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(line)))
		decoder.UseNumber()
		if decoder.Decode(&request) != nil {
			continue
		}
		var result any
		switch request["method"] {
		case "initialize":
			result = initializeFixture()
		case "notifications/initialized":
			continue
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "fixture_echo"}}}
		case "tools/call":
			if delay, _ := strconv.Atoi(os.Getenv("MCP_FIXTURE_DELAY_MS")); delay > 0 {
				time.Sleep(time.Duration(delay) * time.Millisecond)
			}
			result = map[string]any{"content": []any{}, "env_ok": os.Getenv("CONFIGURED_FIXTURE") == "yes", "parent_secret_leaked": os.Getenv("OTTO_PARENT_SECRET") != ""}
		default:
			continue
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result})
		fmt.Println(string(raw))
		if request["method"] == "tools/list" && os.Getenv("MCP_FIXTURE_EXIT_AFTER_LIST") == "1" {
			os.Exit(0)
		}
	}
}
func stdioFixtureClient(t *testing.T, extra map[string]string) (*Client, string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(t.TempDir(), "pids")
	env := map[string]string{"OTTO_MCP_FIXTURE": "1", "MCP_FIXTURE_TRACE": trace, "CONFIGURED_FIXTURE": "yes"}
	for k, v := range extra {
		env[k] = v
	}
	return NewClient(Transport{Kind: "stdio", Command: executable, Args: []string{"-test.run=^TestMCPStdioPeer$"}, Env: env}), trace
}
func traceSpawns(path string) int {
	raw, _ := os.ReadFile(path)
	return len(strings.Fields(string(raw)))
}
func TestStdioClientSourceReuseAndRealEnvironment(t *testing.T) {
	t.Setenv("OTTO_PARENT_SECRET", "synthetic-parent-secret")
	client, trace := stdioFixtureClient(t, nil)
	defer client.Close()
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatal(tools, err)
	}
	for range 2 {
		result, err := client.CallTool(context.Background(), "fixture_echo", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		content := clientObject(result.Content)
		if content["env_ok"] != true || content["parent_secret_leaked"] != false {
			t.Fatal("configured/base env boundary changed")
		}
	}
	if traceSpawns(trace) != 1 || !client.HasLiveSession() {
		t.Fatalf("stdio not pooled: %d", traceSpawns(trace))
	}
	client.Close()
	if client.HasLiveSession() {
		t.Fatal("closed client still live")
	}
}
func TestStdioClientCancellationDropsSessionAndRestarts(t *testing.T) {
	client, trace := stdioFixtureClient(t, map[string]string{"MCP_FIXTURE_DELAY_MS": "250"})
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := client.CallTool(ctx, "fixture_echo", nil); err == nil {
		t.Fatal("canceled op succeeded")
	}
	if client.HasLiveSession() {
		t.Fatal("canceled session parked unread response")
	}
	if _, err := client.CallTool(context.Background(), "fixture_echo", nil); err != nil {
		t.Fatal(err)
	}
	if traceSpawns(trace) != 2 {
		t.Fatalf("canceled transport reused: %d", traceSpawns(trace))
	}
}

func TestClientSourceVersionAndConfiguredHeaderAppend(t *testing.T) {
	params := clientObject(initRequest()["params"])
	info := clientObject(params["clientInfo"])
	if info["version"] != "0.2.0" {
		t.Errorf("source crate version changed: %v", info["version"])
	}
	observed := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { observed <- r.Header.Clone(); w.WriteHeader(202) }))
	defer server.Close()
	client := &http.Client{}
	sid := "negotiated"
	response, err := httpSend(context.Background(), client, Transport{URL: server.URL, Headers: map[string]string{"Content-Type": "custom/fixture", "Accept": "custom/accept", "Mcp-Session-Id": "configured", "MCP-Protocol-Version": "configured"}}, map[string]any{}, &sid, "2025-06-18")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	headers := <-observed
	for key, want := range map[string][]string{"Content-Type": {"application/json", "custom/fixture"}, "Accept": {"application/json, text/event-stream", "custom/accept"}, "Mcp-Session-Id": {"configured", "negotiated"}, "MCP-Protocol-Version": {"configured", "2025-06-18"}} {
		got := headers.Values(key)
		if len(got) != len(want) {
			t.Errorf("%s=%v want%v", key, got, want)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s=%v want%v", key, got, want)
				break
			}
		}
	}
}
func TestStdioClientSourceConcurrentBurstKeepsTwoProcesses(t *testing.T) {
	client, trace := stdioFixtureClient(t, map[string]string{"MCP_FIXTURE_DELAY_MS": "400"})
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 6)
	for range 6 {
		go func() { _, err := client.CallTool(context.Background(), "fixture_echo", nil); done <- err }()
	}
	for range 6 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := traceSpawns(trace); got != 2 {
		t.Fatalf("burst spawned%d processes; source pool holds2", got)
	}
}
func TestHTTPQueuedCallRechecksAuthorizationAfterAdmission(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls, initialized atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		var result any = map[string]any{}
		switch request["method"] {
		case "initialize":
			initialized.Add(1)
			result = initializeFixture()
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/call":
			calls.Add(1)
			close(entered)
			<-release
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result})
	}))
	defer server.Close()
	client := NewClient(Transport{Kind: "http", URL: server.URL})
	defer client.Close()
	if _, err := client.CallToolChecked(context.Background(), "warmup", nil, func(context.Context) error { return errors.New("warmup denied") }); err == nil {
		t.Fatal("denied warmup executed")
	}
	first := make(chan error, 1)
	go func() { _, err := client.CallTool(context.Background(), "first", nil); first <- err }()
	<-entered
	var revoked atomic.Bool
	second := make(chan error, 1)
	go func() {
		_, err := client.CallToolChecked(context.Background(), "queued", nil, func(context.Context) error {
			if revoked.Load() {
				return errors.New("revoked while queued")
			}
			return nil
		})
		second <- err
	}()
	time.Sleep(30 * time.Millisecond)
	revoked.Store(true)
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	var checked *CheckedCallError
	if err := <-second; !errors.As(err, &checked) || !checked.Denied {
		t.Fatalf("queued revocation not denied: %v", err)
	}
	if calls.Load() != 1 || initialized.Load() != 1 {
		t.Fatalf("queued call delivered or opened needless session calls%d init%d", calls.Load(), initialized.Load())
	}
}

func TestStdioDeadParkedSessionReplacedOnceAndChildrenReaped(t *testing.T) {
	client, trace := stdioFixtureClient(t, map[string]string{"MCP_FIXTURE_EXIT_AFTER_LIST": "1"})
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	session := client.slots[0].session
	client.mu.Unlock()
	select {
	case <-session.process.waited:
	case <-time.After(3 * time.Second):
		t.Fatal("fixture did not exit")
	}
	if _, err := client.CallTool(context.Background(), "fixture_echo", nil); err != nil {
		t.Fatal(err)
	}
	if traceSpawns(trace) != 2 {
		t.Fatalf("dead parked session replacement count%d", traceSpawns(trace))
	}
	client.Close()
	raw, _ := os.ReadFile(trace)
	for _, text := range strings.Fields(string(raw)) {
		pid, _ := strconv.Atoi(text)
		process, _ := os.FindProcess(pid)
		if err := process.Signal(syscall.Signal(0)); err == nil {
			t.Fatalf("owned child%d remained after close/reap", pid)
		}
	}
}
func TestStdioSourceStartupErrorRedactsConfiguredSecret(t *testing.T) {
	client, _ := stdioFixtureClient(t, map[string]string{"MCP_FIXTURE_STARTUP_ERROR": "yes", "CONFIGURED_SECRET": "synthetic-secret-token"})
	defer client.Close()
	_, err := client.ListTools(context.Background())
	if err == nil || !strings.Contains(err.Error(), "server stderr") || strings.Contains(err.Error(), "synthetic-secret-token") || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("startup diagnostic/redaction changed: %v", err)
	}
}
func TestHTTPSourceMalformedHandshakeStopsInitializedAndCall(t *testing.T) {
	for _, mode := range []string{"version", "capabilities", "serverInfo", "id", "error", "envelope"} {
		t.Run(mode, func(t *testing.T) {
			var later atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request map[string]any
				json.NewDecoder(r.Body).Decode(&request)
				if request["method"] != "initialize" {
					later.Add(1)
					w.WriteHeader(202)
					return
				}
				result := initializeFixture()
				message := map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result}
				switch mode {
				case "version":
					result["protocolVersion"] = "2099-01-01"
				case "capabilities":
					result["capabilities"] = nil
				case "serverInfo":
					result["serverInfo"] = map[string]any{}
				case "id":
					message["id"] = "1"
				case "error":
					message["error"] = map[string]any{"code": -1}
				case "envelope":
					message["jsonrpc"] = "1.0"
				}
				json.NewEncoder(w).Encode(message)
			}))
			defer server.Close()
			client := NewClient(Transport{Kind: "http", URL: server.URL})
			defer client.Close()
			if _, err := client.CallTool(context.Background(), "fixture", nil); err == nil {
				t.Fatal("bad handshake accepted")
			}
			if later.Load() != 0 || client.HasLiveSession() {
				t.Fatal("bad handshake announced initialized/called tool/parked")
			}
		})
	}
}
func TestHTTPSourceSessionExpiryRetriesFreshOnlyWhenAlreadyParked(t *testing.T) {
	var initialized, attempts, executed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		var result any = map[string]any{}
		switch request["method"] {
		case "initialize":
			n := initialized.Add(1)
			w.Header().Set("Mcp-Session-Id", strconv.Itoa(int(n)))
			result = initializeFixture()
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = map[string]any{"tools": []any{}}
		case "tools/call":
			attempts.Add(1)
			if r.Header.Get("Mcp-Session-Id") == "1" {
				w.WriteHeader(404)
				return
			}
			executed.Add(1)
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result})
	}))
	defer server.Close()
	client := NewClient(Transport{Kind: "http", URL: server.URL})
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	var checks atomic.Int32
	if _, err := client.CallToolChecked(context.Background(), "fixture", nil, func(context.Context) error { checks.Add(1); return nil }); err != nil {
		t.Fatal(err)
	}
	if initialized.Load() != 2 || attempts.Load() != 2 || executed.Load() != 1 || checks.Load() != 3 {
		t.Fatalf("expiry retry semantics init%d attempts%d effects%d checks%d", initialized.Load(), attempts.Load(), executed.Load(), checks.Load())
	}
}

func TestHTTPSourceEmptySessionHeaderIsStillPresent(t *testing.T) {
	var observed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		if request["method"] == "initialize" {
			w.Header().Set("Mcp-Session-Id", "")
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": initializeFixture()})
			return
		}
		if _, present := r.Header[http.CanonicalHeaderKey("Mcp-Session-Id")]; !present {
			t.Error("source Some(empty) session header dropped")
		} else {
			observed.Store(true)
		}
		if request["method"] == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": map[string]any{"tools": []any{}}})
	}))
	defer server.Close()
	client := NewClient(Transport{Kind: "http", URL: server.URL})
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !observed.Load() {
		t.Fatal("empty session ID not retained")
	}
}
