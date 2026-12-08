package uibridge

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/sourcehttp"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// These are isolated HTTP protocol fixtures, not fabricated DB engine results.
// Native endpoint failure/authority is exercised separately with connectionshttp.
func TestUISelfPostSourceBodyErrorsAndOwnedPersonCredentials(t *testing.T) {
	for _, test := range []struct {
		name      string
		status    int
		body      string
		truncated bool
		kind      core.Kind
		want      string
	}{
		{"empty-success", 200, "", false, 0, `{"ok":true}`},
		{"malformed-success", 200, "not json", false, 0, "null"},
		{"source-ordered-success", 200, `{"z":1,"a":2}`, false, 0, `{"z":1,"a":2}`},
		{"native-forbidden", 403, `{"message":"fixture native authorization refused"}`, false, core.Forbidden, "403 Forbidden: fixture native authorization refused"},
		{"read-error-success", 200, `{"partial":`, true, 0, `{"ok":true}`},
		{"read-error-forbidden", 403, `{"message":"must be discarded"}`, true, core.Forbidden, "403 Forbidden: "},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			store, e := state.Open(ctx, filepath.Join(t.TempDir(), "self-post.db"))
			if e != nil {
				t.Fatal(e)
			}
			defer store.Close()
			_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('owner','owner','synthetic','Owner',0,'2026-01-01T00:00:00Z')`)
			if e != nil {
				t.Fatal(e)
			}
			authority := auth.New(store)
			observed := make(chan string, 1)
			var cleaned atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				a, e := authority.Authenticate(r.Context(), token)
				if e != nil || a.EffectiveUser.ID != "owner" || a.MCPOnly || a.ManagedSessionID != nil || a.MCPSessionID != nil {
					t.Error("self-call lacked native person credential")
				}
				if r.Method != "POST" || r.URL.Path != "/native-fixture" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Otto-Agent") != "mcp-outward" {
					t.Error("source self-call wire contract changed")
				}
				raw, _ := io.ReadAll(r.Body)
				if string(raw) != `{"statement":"synthetic"}` {
					t.Error("body altered")
				}
				observed <- token
				if test.truncated {
					w.Header().Set("Content-Length", "1000")
				}
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			service := &RunService{options: RunOptions{Auth: authority, BaseURL: server.URL + "/", NewHeadlessClient: func(timeout time.Duration) (*http.Client, func(), error) {
				if timeout != 7*time.Second {
					t.Error("command budget not passed")
				}
				pool, e := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: 90 * time.Second})
				if e != nil {
					return nil, nil, e
				}
				return &http.Client{Transport: pool, Timeout: timeout, CheckRedirect: netguard.SourceRedirectPolicy}, func() { cleaned.Add(1); pool.CloseIdleConnections() }, nil
			}}}
			body := orderedjson.New()
			body.Set("statement", "synthetic")
			v, e := service.selfPost(ctx, "owner", "/native-fixture", body, 7*time.Second)
			if test.kind != 0 {
				var domain core.Error
				if !errors.As(e, &domain) || domain.Kind != test.kind || domain.Detail != test.want {
					t.Fatalf("error class/detail: %v", e)
				}
			} else {
				if e != nil {
					t.Fatal(e)
				}
				raw, _ := orderedjson.Marshal(v)
				if string(raw) != test.want {
					t.Fatalf("source success shape %s", raw)
				}
			}
			if cleaned.Load() != 1 {
				t.Fatal("owned client not closed")
			}
			if _, e := authority.Authenticate(ctx, <-observed); e == nil {
				t.Fatal("ephemeral UI token survived request")
			}
		})
	}
}
func TestUISelfPostRevokesAfterFactoryFailureAndCallerCancellation(t *testing.T) {
	for _, failFactory := range []bool{true, false} {
		t.Run(map[bool]string{true: "factory-error", false: "caller-cancel"}[failFactory], func(t *testing.T) {
			ctx := context.Background()
			store, e := state.Open(ctx, filepath.Join(t.TempDir(), "cleanup.db"))
			if e != nil {
				t.Fatal(e)
			}
			defer store.Close()
			_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('owner','owner','synthetic','Owner',0,'2026-01-01T00:00:00Z')`)
			if e != nil {
				t.Fatal(e)
			}
			authority := auth.New(store)
			started := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				close(started)
				<-r.Context().Done()
			}))
			defer server.Close()
			var cleanup atomic.Int32
			service := &RunService{options: RunOptions{Auth: authority, BaseURL: server.URL, NewHeadlessClient: func(timeout time.Duration) (*http.Client, func(), error) {
				if failFactory {
					return nil, nil, errors.New("synthetic construction error")
				}
				pool, e := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{}), sourcehttp.Options{IdleTimeout: 90 * time.Second})
				if e != nil {
					return nil, nil, e
				}
				return &http.Client{Transport: pool, Timeout: timeout, CheckRedirect: netguard.SourceRedirectPolicy}, func() { cleanup.Add(1); pool.CloseIdleConnections() }, nil
			}}}
			call, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, e := service.selfPost(call, "owner", "/native-fixture", orderedjson.New(), 5*time.Second)
				done <- e
			}()
			if !failFactory {
				select {
				case <-started:
					cancel()
				case <-time.After(2 * time.Second):
					t.Fatal("request did not reach private peer")
				}
			}
			select {
			case e := <-done:
				if e == nil {
					t.Fatal("failure fabricated success")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("self-call did not join")
			}
			rows, e := authority.ListAPITokens(ctx, "owner")
			if e != nil || len(rows) != 0 {
				t.Fatal("UI token survived failure/cancellation")
			}
			if !failFactory && cleanup.Load() != 1 {
				t.Fatal("cancellation leaked owned client")
			}
		})
	}
}
