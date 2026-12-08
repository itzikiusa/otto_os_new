package selfcall

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExecutorUsesActualAuthAndTargetWorkspaceAuthority(t *testing.T) {
	store, authority, cache, _ := fixture(t)
	for _, query := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Fixture','/outside','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','user','viewer')`} {
		if _, err := store.Writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	roles := access.NewRoleChecker(store)
	var delivered atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential, err := authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil {
			http.Error(w, "unauthorized", 401)
			return
		}
		if err := roles.Check(r.Context(), credential.EffectiveUser, "ws", auth.Editor); err != nil {
			w.WriteHeader(403)
			io.WriteString(w, `{"message":"requires editor"}`)
			return
		}
		delivered.Add(1)
		io.WriteString(w, `{"accepted":true}`)
	}))
	defer server.Close()
	executor, err := NewExecutor(ExecutorOptions{Cache: cache, Client: server.Client(), BaseURL: server.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"account_id": "synthetic", "project_key": "P", "issue_type": "Task", "summary": "synthetic"}
	_, err = executor.Execute(context.Background(), "user", "create_issue", args, nil)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Upstream || !strings.Contains(problem.Detail, "403 Forbidden: requires editor") || delivered.Load() != 0 {
		t.Fatal("self-call bypassed real endpoint RBAC", err)
	}
	if _, err := store.Writer.Exec(`UPDATE workspace_members SET role='editor' WHERE workspace_id='ws' AND user_id='user'`); err != nil {
		t.Fatal(err)
	}
	if _, err := executor.Execute(context.Background(), "user", "create_issue", args, nil); err != nil || delivered.Load() != 1 {
		t.Fatal("actual endpoint role change not applied", err)
	}
	var count int
	if err := store.Reader.QueryRow(`SELECT count(*) FROM auth_sessions WHERE label='mcp-otto-exec'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("self-call token not reused", count, err)
	}
}
func TestExecutorOwnBudgetReportsAmbiguousActualWrite(t *testing.T) {
	_, _, cache, _ := fixture(t)
	var delivered atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		delivered.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("private peer did not observe cancel after fully reading POST")
		}
	}))
	defer server.Close()
	executor, err := NewExecutor(ExecutorOptions{Cache: cache, Client: server.Client(), BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"account_id": "synthetic", "project_key": "P", "issue_type": "Task", "summary": "synthetic"}
	_, err = executor.executeBudget(context.Background(), "user", "create_issue", args, nil, 200*time.Millisecond)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Upstream || delivered.Load() != 1 || !strings.Contains(problem.Detail, "may") || !strings.Contains(problem.Detail, "synthetic") {
		t.Fatalf("actual write timeout lost source ambiguity: %v", err)
	}
}
func TestExecutorCacheCloseCancelsHTTPBeforeDrainingHeldLease(t *testing.T) {
	_, _, cache, _ := fixture(t)
	entered := make(chan struct{})
	left := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(left) }))
	defer server.Close()
	executor, err := NewExecutor(ExecutorOptions{Cache: cache, Client: server.Client(), BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := executor.Execute(context.Background(), "user", "list_issue_projects", map[string]any{"account_id": "synthetic"}, nil)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("HTTP did not start")
	}
	closed := make(chan struct{})
	go func() { cache.Close(); close(closed) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("shutdown HTTP became success")
		}
	case <-time.After(time.Second):
		t.Fatal("cache shutdown did not cancel borrowed HTTP")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("cache stuck draining HTTP token lease")
	}
	select {
	case <-left:
	case <-time.After(time.Second):
		t.Fatal("actual peer did not observe cancellation")
	}
}

func TestExecutorHTTPPreservesRealSessionCredentialClass(t *testing.T) {
	store, authority, cache, _ := fixture(t)
	for _, query := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Fixture','/outside','2026-01-01T00:00:00Z')`, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('agent','ws','agent','shell','Fixture','idle','/outside','user','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`} {
		if _, err := store.Writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	seen := make(chan auth.Context, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential, err := authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil {
			t.Error("real self-call token rejected")
			http.Error(w, "unauthorized", 401)
			return
		}
		seen <- credential
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	executor, err := NewExecutor(ExecutorOptions{Cache: cache, Client: server.Client(), BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	session := "agent"
	for _, bound := range []*string{nil, &session, nil} {
		if _, err := executor.Execute(context.Background(), "user", "list_issue_projects", map[string]any{"account_id": "synthetic"}, bound); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		credential := <-seen
		if credential.EffectiveUser.ID != "user" || credential.MCPOnly || credential.Scope != nil {
			t.Fatal("source effective authority changed")
		}
		if i == 1 {
			if credential.ManagedSessionID == nil || *credential.ManagedSessionID != "agent" {
				t.Fatal("bound self-call laundered agent into person")
			}
		} else if credential.ManagedSessionID != nil {
			t.Fatal("person self-call retained agent class")
		}
	}
}
