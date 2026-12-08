package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type invokeFixture struct {
	store          *state.Store
	service        *mcp.Service
	server         mcp.ServerDetail
	tools          *mcprepo.Tools
	calls, starts  atomic.Int32
	initializeHook atomic.Pointer[func() error]
	callStarted    chan struct{}
	blockCall      atomic.Bool
}

func newInvokeFixture(t *testing.T) *invokeFixture {
	t.Helper()
	ctx := context.Background()
	f := &invokeFixture{}
	var err error
	f.store, err = state.Open(ctx, filepath.Join(t.TempDir(), "invoke.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.store.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','fixture','U',1,'2026-01-01T00:00:00Z'),('v','v','fixture','V',1,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','fixture','/outside','2026-01-01T00:00:00Z')`} {
		if _, err = f.store.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		var result any = map[string]any{}
		switch req["method"] {
		case "initialize":
			f.starts.Add(1)
			if hook := f.initializeHook.Load(); hook != nil {
				if err := (*hook)(); err != nil {
					t.Error(err)
				}
			}
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/call":
			f.calls.Add(1)
			if f.blockCall.Load() {
				close(f.callStarted)
				<-r.Context().Done()
				return
			}
			items := make([]any, 501)
			for i := range items {
				items[i] = i
			}
			result = map[string]any{"items": items, "password": "synthetic-password", "isError": false}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	t.Cleanup(peer.Close)
	registry := mcprepo.NewRegistry(f.store)
	f.tools = mcprepo.NewTools(f.store)
	f.server, err = registry.Create(ctx, mcp.NewServerRow{WorkspaceID: "ws", Name: "fixture", Transport: "http", URL: &peer.URL, CreatedBy: "u", Enabled: true, InjectionRisk: "medium", DefaultToolAccess: "allow"})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := access.NewResourceAccessRepo(f.store).GetLivePolicy(ctx, access.MCPServer, f.server.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Mode = access.Legacy
	policy.Rules = nil
	if _, err = access.NewResourceAccessRepo(f.store).PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "u"}); err != nil {
		t.Fatal(err)
	}
	if err = f.tools.UpsertDiscovered(ctx, f.server.ID, []mcp.DiscoveredTool{{Name: "read_items", RiskLabel: "read", InjectionRisk: "low", InputSchema: map[string]any{}, Annotations: map[string]any{}}, {Name: "delete_items", RiskLabel: "dangerous", InjectionRisk: "high", Mutating: true, InputSchema: map[string]any{}, Annotations: map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	f.service, err = mcp.NewService(ctx, mcp.ServiceOptions{Store: f.store, Registry: registry, Tools: f.tools, Approvals: mcprepo.NewApprovals(f.store), Policies: mcprepo.NewPolicies(f.store), Allowlist: mcprepo.NewAllowlist(f.store), CallLog: mcprepo.NewCallLog(f.store)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.service.Close)
	return f
}

func TestSourceInvokeFinalAuthorizationAfterActualInitialize(t *testing.T) {
	for _, mode := range []string{"server", "configuration", "tool", "allowlist", "policy", "approval", "dry-run", "resource"} {
		t.Run(mode, func(t *testing.T) {
			f := newInvokeFixture(t)
			ctx := context.Background()
			hook := func() error {
				switch mode {
				case "server":
					off := false
					_, err := mcprepo.NewRegistry(f.store).Update(ctx, f.server.ID, mcprepo.ServerPatch{Enabled: &off})
					return err
				case "configuration":
					changed := "changed"
					_, err := mcprepo.NewRegistry(f.store).Update(ctx, f.server.ID, mcprepo.ServerPatch{Command: &changed})
					return err
				case "tool", "approval":
					tool, err := f.tools.GetByName(ctx, f.server.ID, "read_items")
					if err != nil {
						return err
					}
					off, on := false, true
					patch := mcprepo.ToolPatch{Enabled: &off}
					if mode == "approval" {
						patch = mcprepo.ToolPatch{RequireApproval: &on}
					}
					_, err = f.tools.Patch(ctx, tool.ID, patch)
					return err
				case "allowlist":
					return mcprepo.NewAllowlist(f.store).ReplaceForWorkspace(ctx, "ws", []mcp.NewAllowlistEntry{{ServerID: f.server.ID, Mode: "deny"}}, "u")
				case "policy", "dry-run":
					effect := "deny"
					if mode == "dry-run" {
						effect = "require_dry_run"
					}
					_, err := mcprepo.NewPolicies(f.store).Create(ctx, mcp.NewPolicy{Name: "live-change", Enabled: true, Effect: effect, Match: map[string]any{}, CreatedBy: "u"})
					return err
				case "resource":
					repo := access.NewResourceAccessRepo(f.store)
					policy, err := repo.GetLivePolicy(ctx, access.MCPServer, f.server.ID)
					if err != nil {
						return err
					}
					policy.Mode = access.Enforced
					policy.Rules = nil
					if _, err = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "u"}); err != nil {
						return err
					}
					_, err = f.store.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='u'`)
					return err
				}
				return nil
			}
			f.initializeHook.Store(&hook)
			out, err := f.service.Invoke(ctx, f.server.ID, "read_items", map[string]any{}, invokeContext())
			if err != nil || out.Decision != "denied" || f.calls.Load() != 0 || f.starts.Load() != 1 {
				t.Fatal(mode, out, err, f.calls.Load(), f.starts.Load())
			}
			var count int
			var decision string
			if err = f.store.Reader.QueryRow(`SELECT count(*),decision FROM mcp_call_log`).Scan(&count, &decision); err != nil || count != 1 || decision != "denied" {
				t.Fatal(count, decision, err)
			}
		})
	}
}

func TestSourceInvokeCancellationFinalizesExistingAudit(t *testing.T) {
	f := newInvokeFixture(t)
	f.callStarted = make(chan struct{})
	f.blockCall.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.service.Invoke(ctx, f.server.ID, "read_items", map[string]any{}, invokeContext())
		done <- err
	}()
	select {
	case <-f.callStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("tool never started")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled invoke did not join")
	}
	var count, ok int
	var failure string
	if err := f.store.Reader.QueryRow(`SELECT count(*),ok,error FROM mcp_call_log`).Scan(&count, &ok, &failure); err != nil || count != 1 || ok != 0 || failure != "call aborted before completion" {
		t.Fatal(count, ok, failure, err)
	}
}
func invokeContext() mcp.InvokeContext {
	ws, u := "ws", "u"
	return mcp.InvokeContext{WorkspaceID: &ws, CallerUserID: &u, CallerKind: "ui", Direction: "outbound"}
}
func TestSourceInvokeTerminalGatesAuditOnceBeforeAnyDelivery(t *testing.T) {
	for _, mode := range []string{"disabled-server", "unknown-tool", "disabled-tool", "allowlist", "policy", "dry-run", "audit-failure"} {
		t.Run(mode, func(t *testing.T) {
			f := newInvokeFixture(t)
			ctx := context.Background()
			inv := invokeContext()
			tool := "read_items"
			want := "denied"
			switch mode {
			case "disabled-server":
				off := false
				_, _ = mcprepo.NewRegistry(f.store).Update(ctx, f.server.ID, mcprepo.ServerPatch{Enabled: &off})
			case "unknown-tool":
				tool = "not_discovered"
			case "disabled-tool":
				row, err := f.tools.GetByName(ctx, f.server.ID, tool)
				if err != nil {
					t.Fatal(err)
				}
				off := false
				if _, err = f.tools.Patch(ctx, row.ID, mcprepo.ToolPatch{Enabled: &off}); err != nil {
					t.Fatal(err)
				}
			case "allowlist":
				if err := mcprepo.NewAllowlist(f.store).ReplaceForWorkspace(ctx, "ws", []mcp.NewAllowlistEntry{{ServerID: f.server.ID, Mode: "deny"}}, "u"); err != nil {
					t.Fatal(err)
				}
			case "policy":
				if _, err := mcprepo.NewPolicies(f.store).Create(ctx, mcp.NewPolicy{Name: "no", Enabled: true, Match: map[string]any{}, Effect: "deny", CreatedBy: "u"}); err != nil {
					t.Fatal(err)
				}
			case "dry-run":
				inv.DryRun = true
				tool = "delete_items"
				want = "dry_run"
			case "audit-failure":
				if _, err := f.store.Writer.Exec(`CREATE TRIGGER reject_fixture_audit BEFORE INSERT ON mcp_call_log BEGIN SELECT RAISE(ABORT,'synthetic audit failure'); END`); err != nil {
					t.Fatal(err)
				}
			}
			out, err := f.service.Invoke(ctx, f.server.ID, tool, map[string]any{"password": "synthetic-argument-secret"}, inv)
			if mode == "audit-failure" {
				if err == nil {
					t.Fatal("audit failure allowed execution")
				}
			} else if err != nil || out.Decision != want {
				t.Fatal(out, err)
			}
			if f.calls.Load() != 0 || f.starts.Load() != 0 {
				t.Fatal("terminal stage delivered/spawned", f.calls.Load(), f.starts.Load())
			}
			var count int
			var args string
			if err = f.store.Reader.QueryRow(`SELECT count(*) FROM mcp_call_log`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			expected := 1
			if mode == "audit-failure" {
				expected = 0
			}
			if count != expected {
				t.Fatal("audit cardinality", count, expected)
			}
			if count > 0 {
				if err = f.store.Reader.QueryRow(`SELECT args_redacted_json FROM mcp_call_log LIMIT 1`).Scan(&args); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(args, "synthetic-argument-secret") {
					t.Fatal("argument secret leaked")
				}
			}
		})
	}
}
func TestSourceInvokeActualExecutionAndSingleUseApproval(t *testing.T) {
	f := newInvokeFixture(t)
	ctx := context.Background()
	inv := invokeContext()
	out, err := f.service.Invoke(ctx, f.server.ID, "read_items", map[string]any{}, inv)
	if err != nil || out.Decision != "allowed" || !out.Executed || out.IsError {
		t.Fatal(out, err)
	}
	content := out.Content.(*orderedjson.Object)
	itemValues, present := content.Get("items")
	items := itemValues.([]any)
	password, hasPassword := content.Get("password")
	if !present || !hasPassword || len(items) != 501 || items[500] != "[otto: truncated — 501 items, showing first 500]" || password != "[redacted]" {
		t.Fatal("result cap/redaction changed")
	}
	args := map[string]any{"target": "synthetic"}
	pending, err := f.service.Invoke(ctx, f.server.ID, "delete_items", args, inv)
	if err != nil || pending.Decision != "pending_approval" || pending.ApprovalID == nil || f.calls.Load() != 1 {
		t.Fatal(pending, err)
	}
	if _, err = mcprepo.NewApprovals(f.store).Decide(ctx, *pending.ApprovalID, true, "v", nil); err != nil {
		t.Fatal(err)
	}
	approved, err := f.service.Invoke(ctx, f.server.ID, "delete_items", args, inv)
	if err != nil || !approved.Executed || f.calls.Load() != 2 {
		t.Fatal(approved, err)
	}
	again, err := f.service.Invoke(ctx, f.server.ID, "delete_items", args, inv)
	if err != nil || again.Decision != "pending_approval" || f.calls.Load() != 2 {
		t.Fatal("consumed approval reused", again, err)
	}
	var count, ok, rows int
	var decision string
	if err = f.store.Reader.QueryRow(`SELECT count(*) FROM mcp_call_log`).Scan(&count); err != nil || count != 4 {
		t.Fatal(count, err)
	}
	if err = f.store.Reader.QueryRow(`SELECT decision,ok,rows FROM mcp_call_log WHERE tool='read_items'`).Scan(&decision, &ok, &rows); err != nil || decision != "allowed" || ok != 1 || rows != 501 {
		t.Fatal(decision, ok, rows, err)
	}
}

func TestSourceEvaluatePreviewHasNoAuditOrTransportEffects(t *testing.T) {
	f := newInvokeFixture(t)
	ctx := context.Background()
	policies := mcprepo.NewPolicies(f.store)
	preview, err := f.service.EvaluatePreview(ctx, f.server.ID, "not_discovered", nil)
	if err != nil || preview["risk_label"] != "dangerous" || preview["injection_risk"] != "high" || preview["policy_decision"] != "allow" || preview["reason"] != nil {
		t.Fatal(preview, err)
	}
	for _, effect := range []string{"allow", "deny", "require_approval", "require_dry_run"} {
		row, err := policies.Create(ctx, mcp.NewPolicy{Name: "fixture", Enabled: true, Effect: effect, Reason: func() *string { v := "synthetic reason"; return &v }(), Match: map[string]any{}, CreatedBy: "u"})
		if err != nil {
			t.Fatal(err)
		}
		preview, err = f.service.EvaluatePreview(ctx, f.server.ID, "read_items", nil)
		if err != nil || preview["policy_decision"] != effect || preview["server"] != "fixture" || preview["risk_label"] != "read" {
			t.Fatal(preview, err)
		}
		if effect != "allow" && preview["reason"] != "synthetic reason" {
			t.Fatal(preview)
		}
		if err = policies.Delete(ctx, row.ID); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err = f.store.Reader.QueryRow(`SELECT count(*) FROM mcp_call_log`).Scan(&count); err != nil || count != 0 || f.starts.Load() != 0 || f.calls.Load() != 0 {
		t.Fatal(count, err, f.starts.Load(), f.calls.Load())
	}
}
