package apiclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStreamSSEOnlyHeadTimeoutSharesCookieJarAndNoHistory(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/login" {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "owned", Path: "/"})
			return
		}
		if q.Header.Get("Accept") != "text/event-stream" || q.Header.Get("Cookie") != "sid=owned" || q.Header.Get("X-Twice") != "1" {
			t.Error(q.Header)
		}
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		time.Sleep(80 * time.Millisecond)
		io.WriteString(w, "data: alive\n\n")
	}))
	defer s.Close()
	if _, err := e.Execute(context.Background(), "w1", "alice", ExecuteRequest{URL: s.URL + "/login", Method: "GET"}); err != nil {
		t.Fatal(err)
	}
	ms := uint64(25)
	p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{URL: s.URL, Method: "GET", TimeoutMS: &ms, Headers: []any{map[string]any{"key": "X-Twice", "value": "1"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	resp, err := p.OpenSSE()
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || string(raw) != "data: alive\n\n" {
		t.Fatal(string(raw), err)
	}
	var n int
	if err = r.store.Reader.QueryRow("SELECT count(*) FROM api_history").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
func TestStreamHeadDeadlineAndExecutorCloseOwnsPreparation(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { <-q.Context().Done() }))
	defer s.Close()
	ms := uint64(20)
	p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{URL: s.URL, Method: "GET", TimeoutMS: &ms})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.OpenSSE()
	if err == nil || !strings.Contains(err.Error(), "no response from the server within 20 ms") {
		t.Fatal(err)
	}
	p.Close()
	p, err = e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{URL: s.URL, Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); <-p.Context().Done(); p.Close() }()
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("unjoined")
	}
	if _, err = e.PrepareStream(context.Background(), "w1", Actor{}, ExecuteRequest{}); err == nil {
		t.Fatal("reopened")
	}
}
func TestStreamManagedActorCannotConfirmSecretNewHost(t *testing.T) {
	r := testRepo(t)
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	env, err := r.SaveEnvironment(context.Background(), "w1", "", UpsertEnvironment{Name: "private", Variables: map[string]any{}, SecretKeys: func() *[]string { k := []string{"token"}; return &k }(), SecretValues: map[string]string{"token": "secret"}}, e.secrets)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice", Agent: true}, ExecuteRequest{URL: "https://unbound.invalid", Method: "GET", EnvironmentID: &env.ID, Headers: []any{map[string]any{"key": "Authorization", "value": "{{token}}"}}, ConfirmNewHost: true})
	if p != nil {
		p.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "agent credentials cannot confirm") {
		t.Fatal(err)
	}
}

func TestStreamPreparationRejectsSourceInvalidMethodAndHeaders(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	for _, c := range []struct{ method, key, value, want string }{{"", "", "", "invalid HTTP method ''"}, {"GET", "bad name", "x", "invalid header name 'bad name'"}, {"GET", "X-Test", "x\r\nInjected: y", "invalid header value for 'X-Test'"}} {
		p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: c.method, URL: "http://127.0.0.1:1", Headers: []any{map[string]any{"key": c.key, "value": c.value}}})
		if p != nil {
			p.Close()
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatal(c, err)
		}
	}
}

func TestStreamPreparationRetainsSourceAuthErrorsAndOAuthDefault(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	for _, c := range []struct {
		auth map[string]any
		want string
	}{{map[string]any{"type": "bearer", "token": "x\r\nX: y"}, "invalid *** token"}, {map[string]any{"type": "oauth2", "access_token": "x\r\nX: y"}, "invalid *** token"}, {map[string]any{"type": "api_key", "key": "bad name", "value": "value"}, "invalid *** header name '***'"}, {map[string]any{"type": "api_key", "key": "X-Auth", "value": "bad\r\nvalue"}, "invalid *** header value"}} {
		p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "GET", URL: "http://127.0.0.1:1", Auth: c.auth})
		if p != nil {
			p.Close()
		}
		if err == nil || err.Error() != c.want {
			t.Fatal(c.want, err)
		}
	}
	p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "GET", URL: "http://127.0.0.1:1", Auth: map[string]any{"type": "oauth2", "access_token": "owned", "token_type": ""}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.request.Header.Get("Authorization") != "Bearer owned" {
		t.Fatal(p.request.Header)
	}
}

func TestStreamPreparationUsesSourceFullUnicodeMethodAndCanonicalURL(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "ß", URL: "HTTP://BÜCHER.invalid:80/a b"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.request.Method != "SS" || p.request.URL.String() != "http://xn--bcher-kva.invalid/a%20b" {
		t.Fatal(p.request.Method, p.request.URL)
	}
}

func TestStreamSourceSSEAppendsAcceptWithoutDroppingExplicitRows(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		got := q.Header.Values("Accept")
		if len(got) != 3 || got[0] != "application/a" || got[1] != "application/b" || got[2] != "text/event-stream" {
			t.Error("source Accept append lost", got)
		}
	}))
	defer peer.Close()
	p, err := e.PrepareStream(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{Method: "GET", URL: peer.URL, Headers: []any{map[string]any{"key": "Accept", "value": "application/a"}, map[string]any{"key": "Accept", "value": "application/b"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	resp, err := p.OpenSSE()
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}
