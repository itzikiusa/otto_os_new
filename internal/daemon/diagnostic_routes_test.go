package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/meta"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func diagnosticActualFixture(t *testing.T) (*bootFixture, string, *bytes.Buffer) {
	t.Helper()
	ctx := context.Background()
	s, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	o := privateFixtureBootOptions(t)
	o.Secrets = secrets.NewFileStore(t.TempDir())
	o.apiOrigin = "http://127.0.0.1:65535"
	o.logDir = t.TempDir()
	var out bytes.Buffer
	o.Logger = slog.New(slog.NewJSONHandler(&out, nil))
	a, e := newApplication(ctx, s, o)
	if e != nil {
		s.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { a.Close(); s.Close() })
	f := &bootFixture{a, s, o}
	_, token := seedAccount(t, f, "diagnostics-root", true)
	return f, token, &out
}
func TestDiagnosticMountedSourceLogsAndClientErrors(t *testing.T) {
	t.Parallel()
	f, token, out := diagnosticActualFixture(t)
	path := filepath.Join(f.options.logDir, "ottod.log.2026-06-13")
	if e := os.WriteFile(path, []byte("a\nb\nc\nd\n"), 0600); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/logs/daemon", "", "", nil), 401)
	r := call(t, f.app.handler, "GET", "/api/v1/logs/daemon?mode=tail&lines=2", "", token, nil)
	status(t, r, 200)
	var logs meta.DaemonLogs
	if e := json.Unmarshal(r.Body.Bytes(), &logs); e != nil || logs.Content != "c\nd\n" || logs.Offset != 4 || logs.NextOffset != 8 {
		t.Fatal(logs, e)
	}
	h := call(t, f.app.handler, "HEAD", "/api/v1/logs/daemon?mode=tail&lines=2", "", token, nil)
	status(t, h, 200)
	if h.Body.Len() != 0 || h.Header().Get("Content-Length") != r.Header().Get("Content-Length") {
		t.Fatal("HEAD")
	}
	for _, query := range []string{"lines=-1", "offset=18446744073709551616", "mode=all&mode=tail"} {
		status(t, call(t, f.app.handler, "GET", "/api/v1/logs/daemon?"+query, "", token, nil), 400)
	}
	_, ordinary := seedAccount(t, f, "diagnostic-ordinary", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/logs/daemon", "", ordinary, nil), 403)
	status(t, call(t, f.app.handler, "POST", "/api/v1/client/errors", `{"kind":"effect_loop","message":"private diagnostic sentinel","stack":"stack","route":"#/agents","action":"none"}`, ordinary, nil), 204)
	if !strings.Contains(out.String(), "private diagnostic sentinel") || !strings.Contains(out.String(), "diagnostic-ordinary") || !strings.Contains(out.String(), "otto_client") {
		t.Fatal(out.String())
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/client/errors", `{"kind":"a"}`, ordinary, nil), 422)
	status(t, call(t, f.app.handler, "POST", "/api/v1/client/errors", `{"kind":"a","message":"b"}`, "", nil), 401)
	r = call(t, f.app.handler, "POST", "/api/v1/client/errors", `{"kind":"a","message":"b"}`, ordinary, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	status(t, r, 415)
	for _, p := range []string{"/api/v1/logs/daemon", "/api/v1/client/errors", "/api/v1/walkthroughs/resolve"} {
		r = call(t, f.app.handler, "PURGE", p, "", token, nil)
		status(t, r, 405)
		if r.Header().Get("Allow") == "" {
			t.Fatal("Allow")
		}
	}
}
func TestDiagnosticWalkthroughAuthExtractionAndInvalidOrigin(t *testing.T) {
	t.Parallel()
	f, token, _ := diagnosticActualFixture(t)
	status(t, call(t, f.app.handler, "GET", "/api/v1/walkthroughs/resolve?url=https://evil.example/a", "", "", nil), 401)
	for _, query := range []string{"", "url=a&url=b"} {
		status(t, call(t, f.app.handler, "GET", "/api/v1/walkthroughs/resolve?"+query, "", token, nil), 400)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/walkthroughs/resolve?url=https://evil.example/a", "", token, nil), 400)
}

func TestDiagnosticCloseJoinsOriginalClientErrorBody(t *testing.T) {
	t.Parallel()
	f, token, _ := diagnosticActualFixture(t)
	b := &ingressHeldCloseBody{entered: make(chan struct{}), closing: make(chan struct{}), readReleased: make(chan struct{}), closeReleased: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(b.closeReleased) }) }
	defer release()
	r := httptest.NewRequest("POST", "/api/v1/client/errors", nil)
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	r.Body = b
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	ingressWait(t, b.entered, "client-error body")
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	ingressWait(t, b.closing, "original client-error body Close")
	select {
	case <-closed:
		t.Fatal("Close released request before original IO callback")
	default:
	}
	release()
	ingressWait(t, closed, "client-error app join")
	ingressWait(t, handled, "client-error callback join")
	status(t, call(t, f.app.handler, "POST", "/api/v1/client/errors", `{}`, token, nil), 503)
}
func TestDiagnosticClipsUnicodeWithoutInterpretingFields(t *testing.T) {
	t.Parallel()
	f, token, out := diagnosticActualFixture(t)
	body, _ := json.Marshal(map[string]string{"kind": strings.Repeat("語", 65), "message": strings.Repeat("語", 2001), "stack": strings.Repeat("語", 4001), "route": strings.Repeat("語", 257), "action": strings.Repeat("語", 33)})
	status(t, call(t, f.app.handler, "POST", "/api/v1/client/errors", string(body), token, nil), 204)
	var got map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var row map[string]any
		if json.Unmarshal([]byte(line), &row) == nil && row["target"] == "otto_client" {
			got = row
		}
	}
	if got == nil {
		t.Fatal("no real client log")
	}
	for key, n := range map[string]int{"kind": 64, "stack": 4000, "route": 256, "action": 32} {
		if got[key] != strings.Repeat("語", n)+"…" {
			t.Fatal("clip mismatch", key)
		}
	}
	if got["msg"] != "UI fatal error: "+strings.Repeat("語", 2000)+"…" {
		t.Fatal("message clipping")
	}
}
