package apiclient

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/events"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func allowLocal(t *testing.T, r *Repository, wid string) {
	t.Helper()
	_, e := r.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, wid)
	if e != nil {
		t.Fatal(e)
	}
}
func TestHTTPRealPrivateOptInRepeatedHeadersAndStatus(t *testing.T) {
	r := testRepo(t)
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		sends.Add(1)
		if !reflect.DeepEqual(q.Header.Values("X-Repeat"), []string{"a", "b"}) {
			t.Error(q.Header)
		}
		if q.URL.RawQuery != "existing=1&q=a+b" {
			t.Error(q.URL.RawQuery)
		}
		if q.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Error(q.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(418)
		_, _ = io.WriteString(w, `{"echo":"synthetic-token","ok":true}`)
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	req := ExecuteRequest{Method: "GET", URL: server.URL + "?existing=1", Headers: []any{map[string]any{"key": "X-Repeat", "value": "a"}, map[string]any{"key": "X-Repeat", "value": "b"}}, Query: []any{map[string]any{"key": "q", "value": "a b"}}, Auth: map[string]any{"type": "bearer", "token": "synthetic-token"}}
	if _, err := e.Execute(context.Background(), "w1", "alice", req); err == nil || sends.Load() != 0 {
		t.Fatal("local guard bypass", err, sends.Load())
	}
	allowLocal(t, r, "w1")
	resp, err := e.Execute(context.Background(), "w1", "alice", req)
	if err != nil || resp.Status != 418 || !strings.Contains(resp.Body, "synthetic-token") || strings.Contains(resp.Body, "***") {
		t.Fatal(resp, err)
	}
	var count int
	if err = r.store.Reader.QueryRow("SELECT count(*) FROM api_history WHERE workspace_id='w1'").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}
func TestHTTPFormsCookiesIsolationRedirectAndCancellation(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	allowLocal(t, r, "w2")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "fixture", Path: "/"})
		case "/form":
			b, _ := io.ReadAll(q.Body)
			if string(b) != "q=a%26b" {
				t.Error(string(b))
			}
			_, _ = io.WriteString(w, q.Header.Get("Cookie"))
		case "/redirect":
			http.Redirect(w, q, "/login", 302)
		case "/slow":
			<-q.Context().Done()
		}
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	send := func(wid, actor, path string, req ExecuteRequest) (Response, error) {
		req.Method = "POST"
		req.URL = server.URL + path
		return e.Execute(context.Background(), wid, actor, req)
	}
	if _, err := send("w1", "alice", "/login", ExecuteRequest{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ W, A, Want string }{{"w1", "alice", "sid=fixture"}, {"w1", "bob", ""}, {"w2", "alice", ""}} {
		resp, err := send(c.W, c.A, "/form", ExecuteRequest{BodyMode: "form", Body: "q=%7B%7Bvalue%7D%7D", Vars: map[string]any{"value": "a&b"}})
		if err != nil || resp.Body != c.Want {
			t.Fatal(resp, err)
		}
	}
	no := false
	resp, err := send("w1", "alice", "/redirect", ExecuteRequest{FollowRedirects: &no})
	if err != nil || resp.Status != 302 {
		t.Fatal(resp, err)
	}
	ms := uint64(25)
	start := time.Now()
	if _, err := send("w1", "alice", "/slow", ExecuteRequest{TimeoutMS: &ms}); err == nil || time.Since(start) > time.Second {
		t.Fatal(err, time.Since(start))
	}
}
func TestHTTPGraphQLAndMultipartValidation(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		var gql map[string]any
		if json.Unmarshal(b, &gql) != nil || gql["query"] != "{version}" {
			t.Error(string(b))
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	resp, err := e.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "POST", URL: server.URL, BodyMode: "graphql", Body: `{"query":"{version}","variables":{}}`})
	if err != nil || resp.Body != "ok" {
		t.Fatal(resp, err)
	}
	if _, err = e.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "POST", URL: server.URL, BodyMode: "multipart", Body: `[{"type":"file","key":"f","value":"","missing_content":true}]`}); err == nil {
		t.Fatal("history file with stripped contents sent")
	}
}

func TestHTTPRawBodyDownloadOwnershipAndCap(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	payload := strings.Repeat("z", 600*1024)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, payload)
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	resp, err := e.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL})
	if err != nil || resp.BodyID == nil || !resp.Truncated || len(resp.Body) != 512*1024 || resp.BodyBase64 != "" {
		t.Fatal(resp, err)
	}
	body, _, err := e.RawBody("w1", "alice", *resp.BodyID)
	if err != nil || string(body) != payload {
		t.Fatal(len(body), err)
	}
	for _, scope := range [][2]string{{"w1", "bob"}, {"w2", "alice"}} {
		if _, _, err := e.RawBody(scope[0], scope[1], *resp.BodyID); err == nil {
			t.Fatal("foreign raw body disclosed")
		}
	}
}

type fixtureResolver struct{}

func (fixtureResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}
func TestHTTPGuardedExplicitTLSOverrideAndCookieRedaction(t *testing.T) {
	r := testRepo(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "private", Value: "opaque", Path: "/"})
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	guard := &netguard.Guard{Resolver: fixtureResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	e.guard = guard
	q := ExecuteRequest{Method: "GET", URL: "https://fixture.invalid"}
	if _, err := e.Execute(context.Background(), "w1", "alice", q); err == nil {
		t.Fatal("untrustedTLS accepted bydefault")
	}
	no := false
	q.VerifySSL = &no
	response, err := e.ExecuteFor(context.Background(), "w1", Actor{UserID: "alice", Agent: true}, q)
	if err != nil || response.Body != "ok" {
		t.Fatal(response, err)
	}
	cookie, ok := HeaderValue(response.Headers, "Set-Cookie")
	if !ok || cookie != "***" {
		t.Fatal(cookie, ok)
	}
}

func TestHTTPStoredSecretHostBindingAndAgentCannotConfirm(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	vault := &memorySecrets{values: map[string]string{}}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		if q.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Error(q.Header)
		}
		_, _ = io.WriteString(w, "synthetic-token")
	}))
	defer server.Close()
	owner, err := r.SaveSecureRequest(context.Background(), "w1", "", UpsertRequest{Name: "Owner", Method: "GET", URL: server.URL, Auth: map[string]any{"type": "bearer", "token": "synthetic-token"}}, vault)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, vault)
	q := ExecuteRequest{Method: "GET", URL: server.URL, Auth: owner.Auth}
	response, err := e.Execute(context.Background(), "w1", "alice", q)
	if err != nil || response.Body != "synthetic-token" || calls.Load() != 1 {
		t.Fatal(response, err, calls.Load())
	}
	q.URL = strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	if _, err = e.Execute(context.Background(), "w1", "alice", q); err == nil || calls.Load() != 1 {
		t.Fatal("unbound secret sent", err, calls.Load())
	}
	q.ConfirmNewHost = true
	if _, err = e.ExecuteFor(context.Background(), "w1", Actor{UserID: "alice", Agent: true}, q); err == nil || calls.Load() != 1 {
		t.Fatal("agent confirmed secret send", err, calls.Load())
	}
	response, err = e.Execute(context.Background(), "w1", "alice", q)
	if err != nil || response.Body != "synthetic-token" || calls.Load() != 2 {
		t.Fatal(response, err, calls.Load())
	}
}
func TestHTTPEnvironmentSecretBindingUsesOriginalVariables(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	vault := &memorySecrets{values: map[string]string{}}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, "synthetic-token")
	}))
	defer server.Close()
	keys := []string{"TOKEN"}
	env, err := r.SaveEnvironment(context.Background(), "w1", "", UpsertEnvironment{Name: "Local", Variables: map[string]any{"base": server.URL}, SecretKeys: &keys, SecretValues: map[string]string{"TOKEN": "synthetic-token"}}, vault)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.SaveSecureRequest(context.Background(), "w1", "", UpsertRequest{Name: "Known", Method: "GET", URL: "{{base}}"}, vault)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, vault)
	q := ExecuteRequest{Method: "GET", URL: "{{base}}", EnvironmentID: &env.ID, Headers: []any{map[string]any{"key": "X-Token", "value": "{{TOKEN}}"}}}
	response, err := e.Execute(context.Background(), "w1", "alice", q)
	if err != nil || response.Body != "synthetic-token" {
		t.Fatal(response, err)
	}
	q.Vars = map[string]any{"base": strings.Replace(server.URL, "127.0.0.1", "localhost", 1)}
	if _, err = e.Execute(context.Background(), "w1", "alice", q); err == nil || calls.Load() != 1 {
		t.Fatal("override rebound env secret", err, calls.Load())
	}
}

func TestHTTPHistoryStripsMultipartAndUTF8Caps(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if err := q.ParseMultipartForm(1024); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, strings.Repeat("界", 30000))
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	_, err := e.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "POST", URL: server.URL, BodyMode: "multipart", Body: `[{"key":"f","type":"file","filename":"fixture.txt","value":"c3ludGhldGljLWZpbGUtYnl0ZXM="}]`})
	if err != nil {
		t.Fatal(err)
	}
	var reqRaw, respRaw string
	if err = r.store.Reader.QueryRow("SELECT request_json,response_json FROM api_history WHERE workspace_id='w1'").Scan(&reqRaw, &respRaw); err != nil {
		t.Fatal(err)
	}
	var request, response map[string]any
	_ = json.Unmarshal([]byte(reqRaw), &request)
	_ = json.Unmarshal([]byte(respRaw), &response)
	if strings.Contains(reqRaw, "c3ludGhldGljLWZpbGUtYnl0ZXM=") || request["request_truncated"] != true {
		t.Fatal(request)
	}
	var fields []map[string]any
	_ = json.Unmarshal([]byte(request["body"].(string)), &fields)
	if len(fields) != 1 || fields[0]["missing_content"] != true || fields[0]["size"] != float64(20) {
		t.Fatal(fields)
	}
	if len(response["body"].(string)) > 64*1024 || response["truncated"] != true {
		t.Fatal(len(response["body"].(string)), response["truncated"])
	}
}

func TestHTTPSourceTimeoutZeroMeansDefaultAndLongTimeoutIsRetained(t *testing.T) {
	for _, c := range []struct {
		ms   uint64
		want time.Duration
	}{{0, time.Minute}, {1, time.Millisecond}, {120000, 2 * time.Minute}} {
		if got := timeoutDuration(&c.ms); got != c.want {
			t.Fatal(c.ms, got, c.want)
		}
	}
}
func TestHTTPActualTraceAndMultipartContentType(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	allowLocal(t, r, "w1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/redirect" {
			http.Redirect(w, q, "/final", 302)
			return
		}
		if q.URL.Path == "/multipart" {
			if e := q.ParseMultipartForm(1024); e != nil {
				t.Error(e)
			} else if q.FormValue("field") != "value" {
				t.Error(q.Form)
			}
		}
		w.WriteHeader(201)
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	response, err := e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/redirect", Headers: []any{map[string]any{"key": "X-Repeat", "value": "a"}, map[string]any{"key": "X-Repeat", "value": "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	labels := []string{}
	for _, step := range response.Trace {
		labels = append(labels, step.Label)
	}
	if !reflect.DeepEqual(labels, []string{"Request", "Sent request", "Waiting (TTFB)", "Redirected", "Downloaded", "Completed"}) {
		t.Fatal(response.Trace)
	}
	if response.Trace[1].Detail != "2 header(s)" || response.Trace[3].Detail != "→ "+server.URL+"/final" || response.Trace[4].Detail != "2 B" || response.Trace[5].Level != "success" || response.Trace[5].Detail != "201 Created" {
		t.Fatal(response.Trace)
	}
	response, err = e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "POST", URL: server.URL + "/multipart", BodyMode: "multipart", Body: `[{"key":"field","type":"text","value":"value"}]`, Headers: []any{map[string]any{"key": "Content-Type", "value": "invalid-explicit-multipart"}}})
	if err != nil || response.Status != 201 {
		t.Fatal(response, err)
	}
}

func TestHTTPHistoryHeaderAttributionIsSeparateFromAgentAuthority(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	if _, err := e.ExecuteFor(ctx, "w1", Actor{UserID: "alice", Agent: true}, ExecuteRequest{Method: "GET", URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	rows, err := r.ListHistory(ctx, "w1", HistoryQuery{})
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	source := rows[0].Request.(map[string]any)["source"].(map[string]any)
	if source["kind"] != "human" {
		t.Fatal("managed authority alone must not rewrite source attribution", source)
	}
}

func newTestExecutor(t *testing.T, r *Repository, store secrets.SecretStore) *Executor {
	t.Helper()
	bus, err := events.NewBus(events.DefaultCapacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	executor, err := NewExecutor(r, store, bus)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = executor.Close() })
	return executor
}

func TestExecutorRequiresActualHostDependencies(t *testing.T) {
	r := testRepo(t)
	bus, e := events.NewBus(events.DefaultCapacity)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	vault := &memorySecrets{values: map[string]string{}}
	for _, c := range []struct {
		r *Repository
		s secrets.SecretStore
		b *events.Bus
	}{{nil, vault, bus}, {r, nil, bus}, {r, vault, nil}} {
		if executor, e := NewExecutor(c.r, c.s, c.b); e == nil || executor != nil {
			t.Fatal(executor, e)
		}
	}
}
