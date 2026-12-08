package ottoserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/mcp"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/selfcall"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcprepo"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/repodirectory"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/sourcehttp"
	"otto/internal/state"
	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type runtimeFixture struct {
	blockBackend   atomic.Bool
	observed       chan auth.Context
	store          *state.Store
	authority      *auth.Repo
	settings       *settings.SettingsRepo
	bus            *events.Bus
	runtime        *Runtime
	options        RuntimeOptions
	managed, human auth.Context
	requests       atomic.Int32
}

func newRuntimeFixture(t *testing.T) *runtimeFixture {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "outward.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','synthetic','U',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('` + sourceWS + `','Fixture','/outside','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('` + sourceWS + `','u','editor')`, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('s','` + sourceWS + `','agent','shell','Fixture','idle','/outside','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`} {
		if _, e := store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	authority := auth.New(store)
	human, _, e := authority.IssueAPIToken(ctx, "u", nil)
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := authority.IssueSessionAPIToken(ctx, "u", "s")
	if e != nil {
		t.Fatal(e)
	}
	humanAuth, e := authority.Authenticate(ctx, human)
	if e != nil {
		t.Fatal(e)
	}
	managedAuth, e := authority.Authenticate(ctx, managed)
	if e != nil {
		t.Fatal(e)
	}
	f := &runtimeFixture{observed: make(chan auth.Context, 32), store: store, authority: authority, settings: settings.New(store), bus: bus, human: humanAuth, managed: managedAuth}
	workspace, e := workspacehttp.New(workspacehttp.Options{Repo: workspaces.New(store), Resolve: func(r *http.Request) (auth.Context, error) {
		return authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Policy: workspacehttp.NewPolicy(store, func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }), Home: func() (string, bool) { return t.TempDir(), true }})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		a, _ := authority.Authenticate(r.Context(), token)
		f.observed <- a
		if f.blockBackend.Load() {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/workspaces") {
			workspace.ServeHTTP(w, r)
		} else {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	cache, e := selfcall.New(ctx, selfcall.Options{Store: store, Auth: authority})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(cache.Close)
	pool, e := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: time.Minute})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.CloseIdleConnections)
	client := &http.Client{Transport: pool, CheckRedirect: netguard.SourceRedirectPolicy}
	sessions := sessionsrepo.New(store)
	refs, e := agentrefs.NewService(agentrefs.Options{Cache: cache, Client: client, BaseURL: server.URL, Sessions: sessions})
	if e != nil {
		t.Fatal(e)
	}
	executor, e := selfcall.NewExecutor(selfcall.ExecutorOptions{Cache: cache, Client: client, BaseURL: server.URL})
	if e != nil {
		t.Fatal(e)
	}
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "runtime-fixture"})
	if e != nil {
		t.Fatal(e)
	}
	bridge, e := uibridge.New(uibridge.Options{BootID: "runtime-fixture", BootRestore: func() *uibridge.BootRestore { return &uibridge.BootRestore{} }})
	if e != nil {
		t.Fatal(e)
	}
	ui, e := uibridge.NewRunService(uibridge.RunOptions{Bridge: bridge, Sessions: sessions, Refs: refs, Auth: authority, Events: bus, BaseURL: server.URL, NewHeadlessClient: func(time.Duration) (*http.Client, func(), error) {
		return nil, nil, errors.New("headless HTTP capability not composed in this runtime fixture")
	}})
	if e != nil {
		t.Fatal(e)
	}
	repositories, e := repodirectory.New(repodirectory.Options{Store: store, Sessions: sessions, Source: fixtureOttoRepoSource{store: gitservice.NewStore(store)}, LookupEnv: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatal(e)
	}
	f.options = RuntimeOptions{Store: store, Events: bus, Sessions: sessions, AgentPolicy: policy, References: refs, UI: ui, SelfCalls: executor, Repositories: repositories, Artifacts: designhall.NewStore(store)}
	f.runtime, e = NewRuntime(ctx, f.options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(f.runtime.Close)
	return f
}
func (f *runtimeFixture) enable(t *testing.T, tools ...string) {
	t.Helper()
	for key, value := range map[string]any{"mcp_otto_server_enabled": true, "mcp_otto_server_tools": tools, "mcp_otto_server_ui_tools_known": []string{}} {
		raw, _ := json.Marshal(value)
		if e := f.settings.Put(context.Background(), key, raw); e != nil {
			t.Fatal(e)
		}
	}
}
func envelope(t *testing.T, v any, e error, decision string, executed bool) any {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	if field(v, "decision") != decision || field(v, "executed") != executed {
		raw, _ := orderedjson.Marshal(v)
		t.Fatalf("unexpected governed envelope %s", raw)
	}
	return v
}
func invoke(t *testing.T, f *runtimeFixture, a auth.Context, tool, arguments string, dry bool) any {
	t.Helper()
	v, e := f.runtime.Invoke(context.Background(), a, tool, ordered(t, arguments), dry, nil)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestRuntimeSourceInitialScopeEnableAndSessionUI(t *testing.T) {
	f := newRuntimeFixture(t)
	v := invoke(t, f, f.managed, "otto.get_session", `{"session_id":"`+sourceConnection+`"}`, false)
	envelope(t, v, nil, "denied", false)
	if field(v, "reason") != "the Otto MCP server is disabled" {
		t.Fatal("default enabled policy changed")
	}
	scoped := f.managed
	scoped.MCPScope = &auth.MCPScope{AllowWrites: false}
	v = invoke(t, f, scoped, "otto.send_message", `{"session_id":"`+sourceConnection+`","message":"synthetic"}`, false)
	envelope(t, v, nil, "denied", false)
	if !strings.HasPrefix(field(v, "reason").(string), "token scope: ") {
		t.Fatal("enable gate ran before token scope")
	}
	v = invoke(t, f, f.managed, "otto.ui_state", `{}`, false)
	envelope(t, v, nil, "error", false)
	if field(v, "code") != "pending_grant" {
		t.Fatal("managed UI default enable exemption lost")
	}
	if f.requests.Load() != 0 {
		t.Fatal("scope/enable/UI grant refusal learned directory/backend data")
	}
	rows, e := mcprepo.NewCallLog(f.store).List(context.Background(), mcprepo.CallLogQuery{Limit: 10})
	if e != nil || len(rows) != 3 {
		t.Fatal("terminal auditing missing", e)
	}
	for _, row := range rows {
		if row.CallerSessionID == nil || *row.CallerSessionID != "s" || row.WorkspaceID == nil || *row.WorkspaceID != sourceWS {
			t.Fatal("audit calling session/workspace binding lost")
		}
	}
}
func TestRuntimeRealDirectoryAndMissingNativeBackend(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "list_workspaces", "get_session")
	v := invoke(t, f, f.managed, "otto.list_workspaces", `{}`, false)
	envelope(t, v, nil, "allowed", true)
	content := field(v, "content")
	items := field(content, "items").([]any)
	if len(items) != 1 || field(items[0], "id") != sourceWS {
		t.Fatal("actual native workspace directory lost")
	}
	v = invoke(t, f, f.managed, "otto.get_session", `{"session_id":"`+sourceConnection+`"}`, false)
	envelope(t, v, nil, "error", true)
	if !strings.Contains(field(field(v, "content"), "error").(string), "404 Not Found") {
		t.Fatal("unported native route fabricated success")
	}
	rows, e := mcprepo.NewCallLog(f.store).List(context.Background(), mcprepo.CallLogQuery{Limit: 10})
	if e != nil || len(rows) != 2 {
		t.Fatal(e)
	}
	for _, row := range rows {
		if row.LatencyMS == nil {
			t.Fatal("execution audit not finalized")
		}
	}
}
func TestRuntimeDangerousDryRunAndFailClosedAudit(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "broadcast_message", "list_workspaces")
	v := invoke(t, f, f.managed, "otto.broadcast_message", `{"message":"synthetic"}`, true)
	envelope(t, v, nil, "dry_run", false)
	if f.requests.Load() != 0 {
		t.Fatal("dry run executed or performed unrelated lookup")
	}
	if _, e := f.store.Writer.Exec(`CREATE TRIGGER fail_runtime_audit BEFORE INSERT ON mcp_call_log BEGIN SELECT RAISE(ABORT,'synthetic audit unavailable'); END`); e != nil {
		t.Fatal(e)
	}
	_, e := f.runtime.Invoke(context.Background(), f.managed, "otto.list_workspaces", ordered(t, `{}`), false, nil)
	if e == nil || f.requests.Load() != 0 {
		t.Fatal("executed without fail-closed audit insert")
	}
	v, e = f.runtime.Invoke(context.Background(), f.managed, "otto.broadcast_message", ordered(t, `{}`), true, nil)
	envelope(t, v, e, "dry_run", false)
}

func TestRuntimeActualHumanApprovalSingleUseAndNoPostWaitEnableRecheck(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "broadcast_message")
	arguments := `{"workspace_id":"` + sourceWS + `","text":"synthetic"}`
	pending := invoke(t, f, f.managed, "otto.broadcast_message", arguments, false)
	envelope(t, pending, nil, "pending_approval", false)
	id := field(pending, "approval_id").(string)
	again := invoke(t, f, f.managed, "otto.broadcast_message", arguments, false)
	if field(again, "approval_id") != id {
		t.Fatal("retry stacked a duplicate card")
	}
	wait := uint64(3)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	done := make(chan any, 2)
	failures := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			v, e := f.runtime.Invoke(ctx, f.managed, "otto.broadcast_message", ordered(t, arguments), false, &wait)
			if e != nil {
				failures <- e
			} else {
				done <- v
			}
		}()
	}
	// Both calls must have subscribed and joined the existing card before the
	// decision. Observe this with real bus receiver counts, not arbitrary sleeps.
	until := time.Now().Add(time.Second)
	receivers := func() int {
		n, _ := f.bus.Publish(events.McpApprovalChanged{ApprovalID: ptr("unrelated-fixture"), Status: "pending"})
		return n
	}
	for receivers() < 2 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if receivers() < 2 {
		t.Fatal("approval waiters were not subscribed")
	}
	if e := f.settings.Put(context.Background(), "mcp_otto_server_enabled", json.RawMessage(`false`)); e != nil {
		t.Fatal(e)
	}
	if _, e := mcprepo.NewApprovals(f.store).Decide(context.Background(), id, true, "u", nil); e != nil {
		t.Fatal(e)
	}
	_, _ = f.bus.Publish(events.McpApprovalChanged{ApprovalID: &id, Status: "approved"})
	executed, denied := 0, 0
	for i := 0; i < 2; i++ {
		select {
		case e := <-failures:
			t.Fatal(e)
		case value := <-done:
			if field(value, "executed") == true {
				executed++
				envelope(t, value, nil, "error", true)
			} else {
				denied++
				envelope(t, value, nil, "denied", false)
				if field(value, "reason") != "approval already used" {
					t.Fatal("shared approved card had wrong terminal denial")
				}
			}
		case <-ctx.Done():
			t.Fatal("human approval did not wake both waiters")
		}
	}
	if executed != 1 || denied != 1 || f.requests.Load() != 1 {
		t.Fatal("single-use approval replayed or post-wait master setting was rechecked")
	}
	row, e := mcprepo.NewApprovals(f.store).Get(context.Background(), id)
	if e != nil || row.Status != "consumed" {
		t.Fatal("approval not atomically consumed", e)
	}
}
func TestRuntimePersonOnlyApprovalReplaysAsActualPerson(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "approve_improvement_edit")
	scope := auth.UnrestrictedMCPScope()
	token, _, e := f.authority.IssueMCPTokenWithScope(context.Background(), "u", nil, scope)
	if e != nil {
		t.Fatal(e)
	}
	credential, e := f.authority.Authenticate(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	_, e = mcprepo.NewAutoApprove(f.store).Create(context.Background(), mcp.NewAutoApproveRule{Name: "Fixture explicit toggle", Enabled: true, Scope: "global", TargetKind: "tool", Target: "approve_improvement_edit", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	value := invoke(t, f, credential, "otto.approve_improvement_edit", `{"edit_id":"synthetic"}`, false)
	envelope(t, value, nil, "pending_approval", false)
	id := field(value, "approval_id").(string)
	if f.requests.Load() != 0 {
		t.Fatal("token grant or auto rule bypassed person-only forced approval")
	}
	if _, e := mcprepo.NewApprovals(f.store).Decide(context.Background(), id, true, "u", nil); e != nil {
		t.Fatal(e)
	}
	value = invoke(t, f, credential, "otto.approve_improvement_edit", `{"edit_id":"synthetic"}`, false)
	envelope(t, value, nil, "error", true)
	a := <-f.observed
	if a.EffectiveUser.ID != "u" || !callerIsHuman(a) {
		t.Fatal("approved person-only replay retained restricted/agent credential")
	}
}
func callerIsHuman(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && !a.IsScoped()
}
func TestRuntimeApprovalClosedBusRetainsOriginalDeadline(t *testing.T) {
	f := newRuntimeFixture(t)
	row, e := mcprepo.NewApprovals(f.store).Create(context.Background(), mcp.NewApproval{Kind: "tool_call", Title: "Fixture pending", RequestedBy: ptr("u"), RequestedByKind: ptr("mcp_server")})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	seconds := uint64(1)
	closed := make(chan struct{})
	go func() {
		timer := time.NewTimer(700 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			f.bus.Close()
		}
		close(closed)
	}()
	started := time.Now()
	decision, e := f.runtime.waitForDecision(ctx, row.ID, &seconds)
	<-closed
	if e != nil || decision != nil {
		t.Fatal(e)
	}
	if elapsed := time.Since(started); elapsed > 1450*time.Millisecond {
		t.Fatalf("closed bus reset existing deadline: %v", elapsed)
	}
}

func TestRuntimeActualRepoApprovalLabelAndArtifactPinAuthority(t *testing.T) {
	f := newRuntimeFixture(t)
	ctx := context.Background()
	for _, query := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('` + otherWS + `','Other','/outside/other','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('` + otherWS + `','u','editor')`, `INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('u','git','view')`} {
		if _, e := f.store.Writer.Exec(query); e != nil {
			t.Fatal(e)
		}
	}
	repo, e := gitservice.NewStore(f.store).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: otherWS, Name: "Target repo", Path: "/outside/target-repo"})
	if e != nil {
		t.Fatal(e)
	}
	f.enable(t, "comment_pr", "design_get")
	value := invoke(t, f, f.managed, "otto.comment_pr", `{"repo_id":"Target repo","number":3,"body":"synthetic"}`, false)
	envelope(t, value, nil, "pending_approval", false)
	id := field(value, "approval_id").(string)
	row, e := mcprepo.NewApprovals(f.store).Get(ctx, id)
	if e != nil || row.WorkspaceID == nil || *row.WorkspaceID != otherWS || row.Detail == nil || !strings.Contains(*row.Detail, "Target repo (workspace: Other)") {
		t.Fatal("actual repo ownership/approval label not used", e)
	}
	again := invoke(t, f, f.managed, "otto.comment_pr", `{"repo_id":"`+repo.ID+`","workspace_id":"`+otherWS+`","number":3,"body":"synthetic"}`, false)
	if field(again, "approval_id") != id {
		t.Fatal("repo name and actual ID did not share canonical approval")
	}
	_, e = f.store.Writer.Exec(`INSERT INTO design_artifacts(id,workspace_id,studio,format,mime,title,created_by,created_at,updated_at) VALUES(? ,?,'frames','html','text/html','Fixture artifact','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, sourceConnection, otherWS)
	if e != nil {
		t.Fatal(e)
	}
	scoped := f.managed
	pin := sourceWS
	scoped.MCPScope = &auth.MCPScope{WorkspaceID: &pin, AllowWrites: true}
	value = invoke(t, f, scoped, "otto.design_get", `{"artifact_id":"`+sourceConnection+`","workspace_id":"`+sourceWS+`"}`, false)
	envelope(t, value, nil, "denied", false)
	if !strings.Contains(field(value, "reason").(string), "token scope:") {
		t.Fatal("artifact's actual workspace did not replace caller claim before pin check")
	}
	if f.requests.Load() != 0 {
		t.Fatal("source direct repo/artifact reads invoked unrelated HTTP")
	}
}
func TestRuntimeActualVaultSelectionBeforeDisabledGateRetainsViewerFallback(t *testing.T) {
	f := newRuntimeFixture(t)
	for _, query := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('` + otherWS + `','Viewer first','/outside/viewer','2025-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('` + otherWS + `','u','viewer')`} {
		if _, e := f.store.Writer.Exec(query); e != nil {
			t.Fatal(e)
		}
	}
	for _, test := range []struct{ tool, want string }{{"vault_read", otherWS}, {"vault_write", sourceWS}} {
		v := invoke(t, f, f.managed, "otto."+test.tool, `{"vault_id":1}`, false)
		envelope(t, v, nil, "denied", false)
		rows, e := mcprepo.NewCallLog(f.store).List(context.Background(), mcprepo.CallLogQuery{Tool: ptr("otto." + test.tool), Limit: 1})
		if e != nil || len(rows) != 1 {
			t.Fatal(e)
		}
		if field(ordered(t, rows[0].ArgsRedactedJSON), "workspace_id") != test.want {
			t.Fatal("vault scope did not precede enable gate", test.tool)
		}
	}
	if _, e := f.store.Writer.Exec(`DELETE FROM workspace_members WHERE workspace_id='` + sourceWS + `'`); e != nil {
		t.Fatal(e)
	}
	v := invoke(t, f, f.managed, "otto.vault_write", `{"vault_id":1}`, false)
	envelope(t, v, nil, "denied", false)
	if f.requests.Load() != 0 {
		t.Fatal("disabled vault prefill performed external lookup")
	}
}
func TestRuntimeAbortFinalizesAuditAndCloseBorrowsDependencies(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "get_session")
	f.blockBackend.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := f.runtime.Invoke(ctx, f.managed, "otto.get_session", ordered(t, `{"session_id":"`+sourceConnection+`"}`), false, nil)
		done <- e
	}()
	select {
	case a := <-f.observed:
		if a.ManagedSessionID == nil || *a.ManagedSessionID != "s" {
			t.Fatal("normal managed self-call lost its session binding")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("self-call did not reach private wire")
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation failed to join")
	}
	rows, e := mcprepo.NewCallLog(f.store).List(context.Background(), mcprepo.CallLogQuery{Limit: 10})
	if e != nil || len(rows) != 1 || rows[0].Error == nil || *rows[0].Error != "call aborted before completion" || rows[0].LatencyMS != nil {
		t.Fatal("aborted audit left allowed row without source failure", e)
	}
	f.runtime.Close()
	if _, e := f.store.Reader.Exec(`SELECT 1`); e != nil {
		t.Fatal("runtime closed borrowed store")
	}
	_, e = f.runtime.Invoke(context.Background(), f.managed, "otto.get_session", nil, false, nil)
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Conflict {
		t.Fatal("closed runtime admitted effect")
	}
}

func TestRuntimeActualAutoRuleAndReadOnlyPolicyOrdering(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "auto-approved", true: "read-only-denied"}[readOnly], func(t *testing.T) {
			f := newRuntimeFixture(t)
			f.enable(t, "broadcast_message")
			if readOnly {
				if _, e := f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id='s'`); e != nil {
					t.Fatal(e)
				}
			}
			rule, e := mcprepo.NewAutoApprove(f.store).Create(context.Background(), mcp.NewAutoApproveRule{Name: "Fixture global auto", Enabled: true, Scope: "global", TargetKind: "tool", Target: "broadcast_message", CreatedBy: "u"})
			if e != nil {
				t.Fatal(e)
			}
			value := invoke(t, f, f.managed, "otto.broadcast_message", `{"workspace_id":"`+sourceWS+`","text":"synthetic"}`, false)
			rows, e := mcprepo.NewCallLog(f.store).List(context.Background(), mcprepo.CallLogQuery{Limit: 10})
			if e != nil || len(rows) != 1 {
				t.Fatal(e)
			}
			if readOnly {
				envelope(t, value, nil, "denied", false)
				if !strings.Contains(field(value, "reason").(string), "read-only") || f.requests.Load() != 0 {
					t.Fatal("read-only binding was bypassed by auto rule")
				}
			} else {
				envelope(t, value, nil, "error", true)
				if rows[0].Decision != "auto_approved" || rows[0].DecisionReason == nil || *rows[0].DecisionReason != mcp.AutoApproveAuditReason(rule) || field(field(value, "auto_approved_by"), "id") != rule.ID {
					t.Fatal("auto rule identity/audit not retained")
				}
			}
		})
	}
}
func TestRuntimeApprovedManagedPersonOnlyDropsSessionBinding(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "approve_improvement_edit")
	value := invoke(t, f, f.managed, "otto.approve_improvement_edit", `{"edit_id":"synthetic"}`, false)
	envelope(t, value, nil, "pending_approval", false)
	id := field(value, "approval_id").(string)
	if _, e := mcprepo.NewApprovals(f.store).Decide(context.Background(), id, true, "u", nil); e != nil {
		t.Fatal(e)
	}
	value = invoke(t, f, f.managed, "otto.approve_improvement_edit", `{"edit_id":"synthetic"}`, false)
	envelope(t, value, nil, "error", true)
	select {
	case actual := <-f.observed:
		if !callerIsHuman(actual) || actual.EffectiveUser.ID != "u" {
			t.Fatal("managed agent's approved person-only call kept session authority")
		}
	case <-time.After(time.Second):
		t.Fatal("approved managed replay did not reach native wire")
	}
}
func TestRuntimeShutdownPendingApprovalJoinsWithoutOwningBus(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "broadcast_message")
	wait := uint64(30)
	done := make(chan any, 1)
	failed := make(chan error, 1)
	go func() {
		v, e := f.runtime.Invoke(context.Background(), f.managed, "otto.broadcast_message", ordered(t, `{"workspace_id":"`+sourceWS+`","text":"synthetic"}`), false, &wait)
		if e != nil {
			failed <- e
		} else {
			done <- v
		}
	}()
	until := time.Now().Add(2 * time.Second)
	for {
		n, _ := f.bus.Publish(events.McpApprovalChanged{ApprovalID: ptr("unrelated"), Status: "pending"})
		if n > 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("shutdown fixture did not enter approval wait")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("runtime close pinned human approval wait")
	}
	select {
	case e := <-failed:
		t.Fatal(e)
	case v := <-done:
		envelope(t, v, nil, "pending_approval", false)
	case <-time.After(time.Second):
		t.Fatal("shutdown failed source pending answer")
	}
	rows, e := mcprepo.NewCallLog(f.store).List(context.Background(), mcprepo.CallLogQuery{Limit: 10})
	if e != nil || len(rows) != 1 || rows[0].Decision != "pending_approval" {
		t.Fatal("source shutdown pending envelope lost terminal audit", e)
	}
	if _, e := f.bus.Publish(events.McpApprovalChanged{Status: "pending"}); errors.Is(e, events.ErrClosed) {
		t.Fatal("runtime closed borrowed bus")
	}
}
func TestRuntimeRequiresActualTypedProviders(t *testing.T) {
	f := newRuntimeFixture(t)
	for _, strip := range []func(*RuntimeOptions){func(o *RuntimeOptions) { o.Store = nil }, func(o *RuntimeOptions) { o.Events = nil }, func(o *RuntimeOptions) { o.Sessions = nil }, func(o *RuntimeOptions) { o.AgentPolicy = nil }, func(o *RuntimeOptions) { o.References = nil }, func(o *RuntimeOptions) { o.UI = nil }, func(o *RuntimeOptions) { o.SelfCalls = nil }, func(o *RuntimeOptions) { o.Repositories = nil }, func(o *RuntimeOptions) { o.Artifacts = nil }} {
		options := f.options
		strip(&options)
		if r, e := NewRuntime(context.Background(), options); e == nil {
			r.Close()
			t.Fatal("missing actual provider constructed a successful runtime")
		}
	}
}

func TestRuntimeAutoRuleLookupFailureStaysGatedAndWarns(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "broadcast_message")
	if _, e := f.store.Writer.Exec(`DROP TABLE mcp_auto_approve_rules`); e != nil {
		t.Fatal(e)
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	value := invoke(t, f, f.managed, "otto.broadcast_message", `{"workspace_id":"`+sourceWS+`","text":"synthetic private argument"}`, false)
	envelope(t, value, nil, "pending_approval", false)
	text := logs.String()
	if !strings.Contains(text, "auto-approve rules unavailable, staying gated") || !strings.Contains(text, "broadcast_message") || !strings.Contains(text, "no such table") {
		t.Fatal("source lookup-failure diagnostic missing")
	}
	if strings.Contains(text, "synthetic private argument") {
		t.Fatal("warning leaked call arguments")
	}
}

func TestRuntimeSourceRPCListAndLegacyUIGrantProjection(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "get_session", "broadcast_message", "ui_state")
	if e := f.settings.Put(context.Background(), "mcp_otto_server_enabled", json.RawMessage(`false`)); e != nil {
		t.Fatal(e)
	}
	scoped := f.managed
	tools := []string{"get_session", "broadcast_message", "ui_state"}
	scoped.MCPScope = &auth.MCPScope{Tools: &tools, AllowWrites: false}
	listed := f.runtime.List(context.Background(), scoped)
	foundRead, foundUI := false, false
	for _, item := range listed {
		if field(item, "name") == "otto.broadcast_message" {
			t.Fatal("readonly token saw mutating catalog entry")
		}
		if field(item, "name") == "otto.get_session" {
			foundRead = true
		}
		if field(item, "name") == "otto.ui_state" {
			foundUI = true
		}
		if object := item.(*orderedjson.Object); object.Len() != 3 {
			t.Fatal("RPC listing leaked status/governance-only fields")
		}
	}
	if !foundRead || !foundUI {
		t.Fatal("master-disabled server prevented source introspection")
	}
	value, e := f.runtime.InvokeLegacy(context.Background(), f.managed, "otto.ui_state", ordered(t, `{}`), false, nil)
	envelope(t, value, e, "error", false)
	if field(value, "ui_granted") != false {
		t.Fatal("legacy UI result did not carry actual current grant")
	}
	if _, e := f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"ui_control":{"enabled":true}}' WHERE id='s'`); e != nil {
		t.Fatal(e)
	}
	value, e = f.runtime.Call(context.Background(), f.managed, "otto.ui_state", ordered(t, `{}`))
	envelope(t, value, e, "allowed", true)
	if _, present := value.(*orderedjson.Object).Get("ui_granted"); present {
		t.Fatal("legacy grant field leaked into shared HTTP RPC core")
	}
	value, e = f.runtime.InvokeLegacy(context.Background(), f.managed, "otto.ui_state", ordered(t, `{}`), false, nil)
	envelope(t, value, e, "allowed", true)
	if field(value, "ui_granted") != true {
		t.Fatal("legacy wrapper cached previous grant")
	}
}

func TestRuntimeHumanAskSourceCardAndShutdownPendingAnswer(t *testing.T) {
	f := newRuntimeFixture(t)
	f.enable(t, "ask_human_approval")
	args := `{"workspace_id":"` + sourceWS + `","title":"Fixture human question","detail":"Synthetic detail"}`
	value := invoke(t, f, f.managed, "otto.ask_human_approval", args, false)
	envelope(t, value, nil, "allowed", true)
	content := field(value, "content")
	id := field(content, "approval_id").(string)
	row, e := mcprepo.NewApprovals(f.store).Get(context.Background(), id)
	if e != nil || row.Kind != "human_ask" || row.RequestedBySessionID != nil || row.ExpiresAt == nil || field(content, "status") != "pending" {
		t.Fatal("source human-ask card shape/binding changed", e)
	}
	expires, e := time.Parse(time.RFC3339Nano, *row.ExpiresAt)
	if e != nil || time.Until(expires) < 23*time.Hour || time.Until(expires) > 25*time.Hour {
		t.Fatal("human ask did not retain24hour expiry", e)
	}
	done := make(chan any, 1)
	failed := make(chan error, 1)
	go func() {
		v, e := f.runtime.Invoke(context.Background(), f.managed, "otto.ask_human_approval", ordered(t, `{"workspace_id":"`+sourceWS+`","title":"Fixture pending shutdown","wait_seconds":30}`), false, nil)
		if e != nil {
			failed <- e
		} else {
			done <- v
		}
	}()
	until := time.Now().Add(2 * time.Second)
	for {
		n, _ := f.bus.Publish(events.McpApprovalChanged{ApprovalID: ptr("unrelated"), Status: "pending"})
		if n > 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("human ask not waiting on actual card")
		}
		time.Sleep(time.Millisecond)
	}
	f.runtime.Close()
	select {
	case e := <-failed:
		t.Fatalf("source shutdown must return human ask pending, got %v", e)
	case v := <-done:
		envelope(t, v, nil, "allowed", true)
		if field(field(v, "content"), "status") != "pending" {
			t.Fatal("human ask shutdown answer changed")
		}
	case <-time.After(time.Second):
		t.Fatal("human ask shutdown did not join")
	}
	rows, e := mcprepo.NewCallLog(f.store).List(context.Background(), mcprepo.CallLogQuery{Limit: 10})
	if e != nil || len(rows) != 2 {
		t.Fatal("human-ask shutdown audit missing", e)
	}
	for _, audit := range rows {
		if !audit.OK || audit.Error != nil || audit.LatencyMS == nil {
			t.Fatal("successful source pending response left aborted/incomplete audit")
		}
	}
}

type fixtureOttoRepoSource struct {
	store *gitservice.Store
}

func (s fixtureOttoRepoSource) ListAllRepos(ctx context.Context) ([]repodirectory.Repo, error) {
	rows, err := s.store.ListAllRepos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]repodirectory.Repo, 0, len(rows))
	for i := range rows {
		r := rows[i]
		out = append(out, repodirectory.Repo{ID: r.ID, WorkspaceID: r.WorkspaceID, Name: r.Name, Path: r.Path, RemoteURL: r.RemoteURL, Provider: r.Provider, GitAccountID: r.GitAccountID, Forge: r.Forge})
	}
	return out, nil
}

func (fixtureOttoRepoSource) CheckoutToplevel(context.Context, string) (string, error) {
	return "", errors.New("git disabled in runtime fixture")
}

func (fixtureOttoRepoSource) CheckoutOriginURL(context.Context, string) (string, error) {
	return "", errors.New("git disabled in runtime fixture")
}
