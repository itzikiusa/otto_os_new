package mcpstdio

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
)

func privateServerOptions(t *testing.T, server *httptest.Server) Options {
	t.Helper()
	options, _ := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "synthetic-session-token", "OTTO_MCP_BASE": server.URL + "///"})
	options.HTTPClient = func(ctx context.Context) (*http.Client, func(), error) {
		return newHTTPClient(ctx, func(string) (string, bool) { return "", false })
	}
	return options
}
func frameToolResult(t *testing.T, frame *orderedjson.Object) (string, bool) {
	t.Helper()
	result := objectField(t, frame, "result")
	content, _ := result.Get("content")
	items, ok := content.([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("content=%T %v", content, content)
	}
	item, ok := items[0].(*orderedjson.Object)
	if !ok {
		t.Fatalf("item=%T", items[0])
	}
	failed, _ := result.Get("isError")
	flag, ok := failed.(bool)
	if !ok {
		t.Fatalf("isError=%T", failed)
	}
	return textField(t, item, "text"), flag
}
func TestServerActualGovernedHTTPDefaultsOrderAndEnvelope(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/mcp/otto-tools/invoke" || r.Method != "POST" {
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-session-token" {
			t.Error("credential mismatch")
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Error("JSON content type missing")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		mu.Lock()
		bodies = append(bodies, string(body))
		number := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch number {
		case 1:
			io.WriteString(w, `{"decision":"pending","executed":false,"approval_id":"synthetic-approval","z_order":1.0,"a_order":"<x>"}`)
		case 2:
			io.WriteString(w, `{"decision":"denied","executed":false,"reason":"actual private authority refused"}`)
		default:
			io.WriteString(w, `{"decision":"allowed","executed":true,"is_error":true}`)
		}
	}))
	defer server.Close()
	options := privateServerOptions(t, server)
	input := `{"id":1,"method":"tools/call","params":{"name":"otto.list_repos","arguments":{"z_first":1.0,"a_second":18446744073709551615}}}` + "\n" +
		`{"id":2,"method":"tools/call"}` + "\n" +
		`{"id":3,"method":"tools/call","params":{"name":"otto.list_repos","arguments":null}}`
	var output bytes.Buffer
	if err := RunServer(context.Background(), strings.NewReader(input), &output, options); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("requests=%d", len(got))
	}
	want := []string{`{"tool":"otto.list_repos","arguments":{"z_first":1.0,"a_second":18446744073709551615}}`, `{"tool":"","arguments":{}}`, `{"tool":"otto.list_repos","arguments":null}`}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("synthetic body%d got %s want %s", i, got[i], want[i])
		}
	}
	frames := stdioFrames(t, output.Bytes())
	if len(frames) != 3 {
		t.Fatalf("frames=%d", len(frames))
	}
	text, failed := frameToolResult(t, frames[0])
	if failed {
		t.Fatal("pending is not source isError")
	}
	expected := "{\n  \"decision\": \"pending\",\n  \"executed\": false,\n  \"approval_id\": \"synthetic-approval\",\n  \"z_order\": 1.0,\n  \"a_order\": \"<x>\"\n}"
	if text != expected {
		t.Errorf("pretty synthetic envelope got %s", text)
	}
	for _, frame := range frames[1:] {
		if _, failed := frameToolResult(t, frame); !failed {
			t.Error("denied/explicit error must be isError")
		}
	}
}

func TestServerActualListingUnavailableAuthorityFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		payload string
	}{
		{"empty authorized catalog", 200, `{"jsonrpc":"2.0","id":"stdio-tools-list","result":{"tools":[]}}`},
		{"missing catalog", 200, `{"jsonrpc":"2.0","id":"stdio-tools-list","result":{}}`},
		{"non-array catalog", 200, `{"jsonrpc":"2.0","id":"stdio-tools-list","result":{"tools":{}}}`},
		{"malformed response", 200, `{`},
		{"wrong response identity", 200, `{"jsonrpc":"2.0","id":"different","result":{"tools":[{"name":"otto.list_workspaces"}]}}`},
		{"wrong protocol", 200, `{"jsonrpc":"1.0","id":"stdio-tools-list","result":{"tools":[{"name":"otto.list_workspaces"}]}}`},
		{"ambiguous reply", 200, `{"jsonrpc":"2.0","id":"stdio-tools-list","error":{"code":-32603},"result":{"tools":[{"name":"otto.list_workspaces"}]}}`},
		{"malformed tool row", 200, `{"jsonrpc":"2.0","id":"stdio-tools-list","result":{"tools":[{"name":"otto.list_workspaces"},{"name":2}]}}`},
		{"revoked bearer", 401, `{"error":"unauthorized"}`},
		{"forbidden", 403, `{"error":"forbidden"}`},
		{"unavailable scoped route", 404, `{"error":"missing"}`},
		{"older host without outward post", 405, `{"error":"method not allowed"}`},
		{"unavailable host", 503, `{"error":"unavailable"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			transport := standaloneProfileListTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls.Add(1)
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/mcp/http" ||
					r.Header.Get("Authorization") != "Bearer synthetic-session-token" {
					t.Errorf("unexpected host path: %s %s", r.Method, r.URL.RequestURI())
				}
				recorder := httptest.NewRecorder()
				recorder.WriteHeader(tc.status)
				io.WriteString(recorder, tc.payload)
				return recorder.Result(), nil
			})
			options, _ := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "synthetic-session-token", "OTTO_MCP_BASE": "http://fixture.invalid"})
			options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
				return &http.Client{Transport: transport}, func() {}, nil
			}
			var output bytes.Buffer
			if err := RunServer(t.Context(), strings.NewReader(`{"id":1,"method":"tools/list"}`), &output, options); err != nil {
				t.Fatal(err)
			}
			const empty = `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}` + "\n"
			if output.String() != empty || calls.Load() != 1 {
				t.Fatalf("unverified authority produced %q in %d request(s)", output.String(), calls.Load())
			}
		})
	}
}

func TestServerActualHTTPStatusUnicodeAndCancellation(t *testing.T) {
	t.Run("unicode-error-body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(503)
			io.WriteString(w, strings.Repeat("界", 301))
		}))
		defer server.Close()
		var output bytes.Buffer
		if err := RunServer(context.Background(), strings.NewReader(`{"id":1,"method":"tools/call"}`), &output, privateServerOptions(t, server)); err != nil {
			t.Fatal(err)
		}
		frames := stdioFrames(t, output.Bytes())
		text, failed := frameToolResult(t, frames[0])
		if !failed {
			t.Fatal("HTTP error must be isError")
		}
		value, err := orderedjson.Decode([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		object := value.(*orderedjson.Object)
		got := textField(t, object, "error")
		want := "daemon returned 503 Service Unavailable: " + strings.Repeat("界", 300)
		if got != want {
			t.Fatalf("Unicode status error mismatch: len%d want%d", len(got), len(want))
		}
	})
	t.Run("active-request-cancel", func(t *testing.T) {
		started := make(chan struct{})
		joined := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			close(started)
			<-r.Context().Done()
			close(joined)
		}))
		defer server.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		var output bytes.Buffer
		go func() {
			done <- RunServer(ctx, strings.NewReader(`{"id":1,"method":"tools/call"}`), &output, privateServerOptions(t, server))
		}()
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("private request did not start")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("actor did not join canceled HTTP request")
		}
		select {
		case <-joined:
		case <-time.After(3 * time.Second):
			t.Fatal("private request did not observe cancellation")
		}
	})
}

func TestServerSourceBudgets(t *testing.T) {
	for _, name := range []string{"otto.api_run_automation", "api_run_automation", "otto.list_repos"} {
		value, _ := orderedjson.Decode([]byte(`{}`))
		if got, want := serverInvokeTimeout(name, value), outward.CallTimeout(strings.TrimPrefix(name, "otto."), value)+15*time.Second; got != want {
			t.Errorf("%s budget %s want%s", name, got, want)
		}
	}
	if serverInvokeTimeout("otto.api_run_automation", nil) <= 180*time.Second {
		t.Fatal(fmt.Sprint("long automation clipped"))
	}
}

func TestServerActualSourceDefaultHeadersAndPoolOwnership(t *testing.T) {
	var opened, closed atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "*/*" {
			t.Errorf("source default Accept=%q", r.Header.Get("Accept"))
		}
		if _, present := r.Header["User-Agent"]; present {
			t.Errorf("source has no implicit user agent: %q", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("Accept-Encoding") != "" {
			t.Errorf("source build omits compression features: %q", r.Header.Get("Accept-Encoding"))
		}
		io.WriteString(w, `{"decision":"allowed","executed":true}`)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
		if state == http.StateClosed {
			closed.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	options := privateServerOptions(t, server)
	var output bytes.Buffer
	input := `{"id":1,"method":"tools/call"}` + "\n" + `{"id":2,"method":"tools/call"}`
	if err := RunServer(context.Background(), strings.NewReader(input), &output, options); err != nil {
		t.Fatal(err)
	}
	if opened.Load() != 1 {
		t.Errorf("source pooled connection count=%d", opened.Load())
	}
	deadline := time.After(3 * time.Second)
	for closed.Load() != 1 {
		select {
		case <-deadline:
			t.Fatal("owned pool cleanup did not close idle connection")
		default:
			time.Sleep(time.Millisecond)
		}
	}
}
