package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"otto/internal/mcpstdio"
	"otto/internal/settings"
)

func TestMCPStdioNativeUpsertCollectionActualGovernance(t *testing.T) {
	clock := newApprovalFixtureClock()
	f := newComposedMCPFixtureWithApprovalClock(t, clock)
	ctx := context.Background()
	session := "mcp-upsert-native-session"
	if _, err := f.boot.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES(?,?,'agent','shell','Upsert governance','idle','/outside',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, session, f.workspace, f.user); err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.authority.IssueSessionAPIToken(ctx, f.user, session)
	if err != nil {
		t.Fatal(err)
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observeApprovalWait15(t, r)
		if f.runtime.handles(r) {
			f.runtime.serveHTTP(w, r)
			return
		}
		f.boot.app.handler.ServeHTTP(w, r)
	}))
	defer peer.Close()
	put := func(key, value string) {
		t.Helper()
		if err := settings.New(f.boot.store).Put(ctx, key, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	put("mcp_otto_server_enabled", "true")
	put("mcp_require_approval_dangerous", "true")
	put("mcp_otto_server_tools", `[]`)
	args := map[string]any{"name": "Synthetic approved request", "collection_name": "Synthetic approved collection", "curl": "curl -X POST https://example.invalid/synthetic -H 'Content-Type: application/json' --data '{\"synthetic\":true}'", "docs_md": "Synthetic docs"}
	run := func() string {
		t.Helper()
		message, _ := json.Marshal(map[string]any{"id": 1, "method": "tools/call", "params": map[string]any{"name": "otto_api_upsert_request", "arguments": args}})
		var output bytes.Buffer
		env := map[string]string{"OTTO_MCP_TOKEN": managed, "OTTO_MCP_BASE": peer.URL, "OTTO_SESSION_ID": session, "OTTO_WORKSPACE_ID": f.workspace}
		ownedCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		readEffects := func() (int, int) {
			var collections, requests int
			if err := f.boot.store.Reader.QueryRow(`SELECT count(*) FROM api_collections WHERE workspace_id=?`, f.workspace).Scan(&collections); err != nil {
				t.Fatal(err)
			}
			if err := f.boot.store.Reader.QueryRow(`SELECT count(*) FROM api_requests WHERE workspace_id=?`, f.workspace).Scan(&requests); err != nil {
				t.Fatal(err)
			}
			return collections, requests
		}
		beforeCollections, beforeRequests := readEffects()
		return runMCPWithApprovalClock(t, clock, ownedCtx, func(runCtx context.Context) (string, error) {
			err := mcpstdio.RunTools(runCtx, mcpstdio.ToolsIO{Reader: strings.NewReader(string(message) + "\n"), Writer: &output, InterruptRead: func() {}, InterruptWrite: func() {}}, mcpstdio.Options{LookupEnv: func(key string) (string, bool) { v, ok := env[key]; return v, ok }, ReadFile: func(string) ([]byte, error) { return nil, errors.New("no ambient credentials") }, FallbackBase: func() (string, error) { return "", errors.New("no ambient daemon") }, Version: "private-upsert-test", Stderr: io.Discard, HTTPClient: func(context.Context) (*http.Client, func(), error) { return peer.Client(), func() {}, nil }})
			return output.String(), err
		}, func() {
			assertActualPendingApproval(t, f.boot.store, "otto.api_upsert_request", session)
			collections, requests := readEffects()
			if collections != beforeCollections || requests != beforeRequests {
				t.Fatal("unapproved virtual wait wrote a collection or request")
			}
		})
	}
	counts := func(wantCollections, wantRequests int) {
		t.Helper()
		var collections, requests int
		if err := f.boot.store.Reader.QueryRow(`SELECT count(*) FROM api_collections WHERE workspace_id=?`, f.workspace).Scan(&collections); err != nil {
			t.Fatal(err)
		}
		if err := f.boot.store.Reader.QueryRow(`SELECT count(*) FROM api_requests WHERE workspace_id=?`, f.workspace).Scan(&requests); err != nil {
			t.Fatal(err)
		}
		if collections != wantCollections || requests != wantRequests {
			t.Fatalf("actual API writes collections=%d requests=%d; want %d/%d", collections, requests, wantCollections, wantRequests)
		}
	}
	denied := run()
	counts(0, 0)
	if !strings.Contains(denied, "denied") && !strings.Contains(denied, "not enabled") {
		t.Fatalf("disabled upsert not denied: %s", denied)
	}
	put("mcp_otto_server_tools", `["api_upsert_request"]`)
	pending := run()
	counts(0, 0)
	if !strings.Contains(pending, "pending_approval") {
		t.Fatalf("native upsert skipped approval: %s", pending)
	}
	var approvalID string
	if err := f.boot.store.Reader.QueryRow(`SELECT id FROM mcp_approvals WHERE tool='otto.api_upsert_request' AND status='pending' ORDER BY created_at DESC LIMIT 1`).Scan(&approvalID); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.runtime.management, "POST", "/api/v1/mcp/approvals/"+approvalID+"/decide", `{"approved":true}`, f.token, nil), 200)
	allowed := run()
	counts(1, 1)
	if !strings.Contains(allowed, "Synthetic approved request") {
		t.Fatalf("approved upsert lost native reply: %s", allowed)
	}
	replay := run()
	counts(1, 1)
	if !strings.Contains(replay, "pending_approval") {
		t.Fatalf("native upsert replay reused approval: %s", replay)
	}
	var method, body string
	if err := f.boot.store.Reader.QueryRow(`SELECT method,body FROM api_requests WHERE workspace_id=?`, f.workspace).Scan(&method, &body); err != nil {
		t.Fatal(err)
	}
	if method != "POST" || !strings.Contains(body, "synthetic") {
		t.Fatalf("curl intent lost: method=%s body=%s", method, body)
	}
}
