package personalagentshttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/agentpolicy"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/notifications"
	"otto/internal/orchestrator"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPersonalAgentSavedReopenOwnerOnlyUpdateAndViewerRefusal(t *testing.T) {
	ctx := context.Background()
	f := httpFixtureNew(t)

	owner, ownerTok := f.member(t, "pa-owner-editor", workspaces.Editor)
	_, otherEditorTok := f.member(t, "pa-other-editor", workspaces.Editor)
	_, adminTok := f.member(t, "pa-ws-admin", workspaces.Admin)
	_, viewerTok := f.member(t, "pa-viewer", workspaces.Viewer)

	// 1) Viewer MUST be refused 403 on create.
	wsList := "/api/v1/workspaces/" + f.workspace.ID + "/personal-agents"
	expect(t, f.call(t, http.MethodPost, wsList, `{"name":"Viewer Forbidden","provider":"codex"}`, viewerTok), http.StatusForbidden)

	// 2) Owner (Editor) creates an ordinary saved Personal Agent with instructions, model, cwd, browser, schedule, and autonomy.
	savedCwd := t.TempDir()
	wCreate := f.call(t, http.MethodPost, wsList, jsonBody(map[string]any{
		"name":     "Morning Ops",
		"avatar":   "ops",
		"soul_md":  "Check overnight incidents and summarize.",
		"provider": "codex",
		"model":    "gpt-5-codex",
		"cwd":      savedCwd,
		"browser":  true,
		"delivery": map[string]any{"type": "none"},
		"enabled":  true,
	}), ownerTok)
	expect(t, wCreate, http.StatusOK)
	created := responseObject(t, wCreate)
	agentID := created["id"].(string)
	agentPath := "/api/v1/personal-agents/" + agentID

	expect(t, f.call(t, http.MethodPost, agentPath+"/schedules", `{"schedule":{"cadence":"daily","hour":8,"minute":0},"timezone":"UTC","directive":"daily check","enabled":true}`, ownerTok), http.StatusOK)
	expect(t, f.call(t, http.MethodPut, agentPath+"/autonomy", `{"goals":[{"text":"Keep queue healthy"}],"rules":[{"text":"Never send external alerts without approval"}]}`, ownerTok), http.StatusOK)

	// 3) Reopen persisted SQLite state in a brand-new state.Store + Manager + Engine + Policy + Handler sharing reopenedDB.
	reopenedDB, e := state.Open(ctx, filepath.Join(f.data, "state.db"))
	if e != nil {
		t.Fatalf("reopen state.db: %v", e)
	}
	t.Cleanup(func() { reopenedDB.Close() })
	reopenedBus, _ := events.NewBus(64)
	t.Cleanup(reopenedBus.Close)
	forbiddenProgram := filepath.Join(f.data, "never-execute-provider")
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{
		"claude": {Cmd: forbiddenProgram}, "codex": {Cmd: forbiddenProgram}, "agy": {Cmd: forbiddenProgram}, "shell": {Cmd: forbiddenProgram},
	}, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	reopenedMgr := sessionmanager.New(sessionsrepo.New(reopenedDB), reopenedBus, registry, sessionmanager.Options{DataDir: f.data, Home: f.home, Isolated: true, IngestBase: "http://127.0.0.1:0"})
	t.Cleanup(func() { _, _ = reopenedMgr.ShutdownAll(context.Background()) })
	reopenedTurns := agentrun.NewService(reopenedMgr)
	t.Cleanup(func() { reopenedTurns.Close(context.Background()) })
	reopenedContexts, e := contextengine.New(contextengine.Options{Library: contextengine.NewLibrary(t.TempDir()), ContextRoot: filepath.Join(f.home, "context"), Env: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatalf("reopen contexts: %v", e)
	}
	reopenedRunner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "must-never-execute"), Home: f.home, Env: [][2]string{{"HOME", f.home}, {"PATH", ""}}, Lifecycle: ctx, Roots: transcript.TranscriptRoots{}})
	if e != nil {
		t.Fatalf("reopen runner: %v", e)
	}
	t.Cleanup(reopenedRunner.Close)
	reopenedDelivery, e := reportdelivery.New(ctx, reportdelivery.Options{Store: reopenedDB, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatalf("reopen delivery: %v", e)
	}
	t.Cleanup(reopenedDelivery.Close)
	nRepo, e := notifications.New(reopenedDB)
	if e != nil {
		t.Fatalf("reopen notices repo: %v", e)
	}
	nSvc, e := notifications.NewService(nRepo, reopenedBus)
	if e != nil {
		t.Fatalf("reopen notices svc: %v", e)
	}
	reopenedNotices, e := automation.NewRunNotices(ctx, automation.RunNoticeOptions{Store: reopenedDB, Notifications: nSvc, Events: reopenedBus})
	if e != nil {
		t.Fatalf("reopen run notices: %v", e)
	}
	t.Cleanup(reopenedNotices.Close)
	reopenedPolicy, e := agentpolicy.New(agentpolicy.Options{Store: reopenedDB, Events: reopenedBus, BootID: "reopened-boot"})
	if e != nil {
		t.Fatalf("reopen policy: %v", e)
	}
	reopenedEngine, e := personalagents.NewEngine(ctx, personalagents.EngineOptions{
		Store: reopenedDB, Manager: reopenedMgr, Turns: reopenedTurns, Contexts: reopenedContexts,
		Orchestrator: orchestrator.NewOrchestrator(reopenedRunner), Delivery: reopenedDelivery,
		Notices: reopenedNotices, Policy: reopenedPolicy, Events: reopenedBus, DataDir: f.data, Home: f.home,
		LookupEnv: func(string) (string, bool) { return "", false }, Pool: personalagents.NewRunPool(1),
	})
	if e != nil {
		t.Fatalf("reopen engine: %v", e)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = reopenedEngine.Close(c)
	})
	reopenedTokens := auth.New(reopenedDB)
	reopenedHandler, e := New(Options{
		Agents:      personalagentsrepo.New(reopenedDB),
		Rooms:       personalagentsrepo.NewRooms(reopenedDB),
		Engine:      reopenedEngine,
		Manager:     reopenedMgr,
		AgentPolicy: reopenedPolicy,
		Events:      reopenedBus,
		DataDir:     f.data,
		Home:        f.home,
		BootID:      "reopened-boot",
		Policy:      NewPolicy(reopenedDB, reopenedPolicy),
		Resolve: func(r *http.Request) (auth.Context, error) {
			return reopenedTokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		},
	})
	if e != nil {
		t.Fatalf("reopen handler: %v", e)
	}
	callReopened := func(method, path, body, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		reopenedHandler.ServeHTTP(w, r)
		return w
	}

	// 4) Reopened GET preserves every saved field and ownership (Viewer may read).
	wGet := callReopened(http.MethodGet, agentPath, "", viewerTok)
	expect(t, wGet, http.StatusOK)
	got := responseObject(t, wGet)
	if got["name"] != "Morning Ops" || got["soul_md"] != "Check overnight incidents and summarize." || got["cwd"] != savedCwd || got["created_by"] != owner.ID {
		t.Fatalf("reopened agent state drifted: %+v", got)
	}
	expect(t, callReopened(http.MethodGet, agentPath+"/autonomy", "", viewerTok), http.StatusOK)
	expect(t, callReopened(http.MethodGet, agentPath+"/schedules", "", viewerTok), http.StatusOK)

	// 5) Viewer refusal across ALL write paths after reopen.
	expect(t, callReopened(http.MethodPatch, agentPath, `{"name":"viewer-rename"}`, viewerTok), http.StatusForbidden)
	expect(t, callReopened(http.MethodPatch, agentPath, `{"soul_md":"viewer-soul"}`, viewerTok), http.StatusForbidden)
	expect(t, callReopened(http.MethodPut, agentPath+"/autonomy", `{"rules":[{"text":"viewer-rule"}]}`, viewerTok), http.StatusForbidden)
	expect(t, callReopened(http.MethodPost, agentPath+"/run", "{}", viewerTok), http.StatusForbidden)
	expect(t, callReopened(http.MethodDelete, agentPath, "", viewerTok), http.StatusForbidden)

	// 6) Non-owner Editor: allowed non-owner-only rename, REFUSED 403 on EVERY owner-only setup/instructions field.
	expect(t, callReopened(http.MethodPatch, agentPath, `{"name":"Morning Ops v2"}`, otherEditorTok), http.StatusOK)
	for _, payload := range []string{
		`{"soul_md":"hijacked instructions"}`,
		`{"provider":"claude"}`,
		`{"model":"gpt-4.1"}`,
		`{"cwd":"/tmp/hijacked"}`,
		`{"browser":false}`,
		`{"delivery":{"type":"webhook","url":"https://evil.invalid/hook"}}`,
	} {
		expect(t, callReopened(http.MethodPatch, agentPath, payload, otherEditorTok), http.StatusForbidden)
	}
	expect(t, callReopened(http.MethodPut, agentPath+"/autonomy", `{"rules":[{"text":"hijacked rule"}]}`, otherEditorTok), http.StatusForbidden)

	afterRefusal := responseObject(t, callReopened(http.MethodGet, agentPath, "", ownerTok))
	if afterRefusal["name"] != "Morning Ops v2" || afterRefusal["soul_md"] != "Check overnight incidents and summarize." || afterRefusal["provider"] != "codex" || afterRefusal["cwd"] != savedCwd {
		t.Fatalf("403 refusals mutated saved agent: %+v", afterRefusal)
	}

	// 7) Original Owner and Workspace Admin CAN update owner-only fields and persist across reads.
	expect(t, callReopened(http.MethodPatch, agentPath, `{"soul_md":"Owner updated instructions."}`, ownerTok), http.StatusOK)
	expect(t, callReopened(http.MethodPatch, agentPath, `{"browser":false}`, adminTok), http.StatusOK)
	finalObj := responseObject(t, callReopened(http.MethodGet, agentPath, "", viewerTok))
	if finalObj["soul_md"] != "Owner updated instructions." || finalObj["browser"] != false {
		t.Fatalf("owner/admin updates did not persist: %+v", finalObj)
	}
}
