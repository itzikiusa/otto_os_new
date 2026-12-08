package daemon

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"

	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedFreshSavedThreadDraftRequiresOwnedCreate(t *testing.T) {
	ctx := t.Context()
	fake := &mountedThreadCreateProvider{attempts: make(chan *mountedThreadCreateAttempt, 1)}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Browser = privateBrowserAdapters(t)
		options.SavedThreadProvider = fake
		options.SavedThreadStarter = fake
	})
	handler := f.app.handler
	owner, ownerToken := seedAccount(t, f, "fresh-draft-owner", false)
	admin, adminToken := seedAccount(t, f, "fresh-draft-admin", false)
	outsider, outsiderToken := seedAccount(t, f, "fresh-draft-outsider", false)
	root := t.TempDir()
	workspacesRepo := workspaces.New(f.store)
	workspace, err := workspacesRepo.Create(ctx, "Fresh draft fixture", root, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspacesRepo.SetMember(ctx, workspace.ID, admin.ID, workspaces.Admin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO user_feature_grants(user_id,feature,capability)
		VALUES (?,'agents','edit'),(?,'agents','edit'),(?,'agents','edit')`, owner.ID, admin.ID, outsider.ID); err != nil {
		t.Fatal(err)
	}

	const native = "fixture-fresh-draft-native"
	attempt := &mountedThreadCreateAttempt{
		spec: make(chan SavedThreadCreateSpec, 1), admitted: make(chan error, 1), release: make(chan struct{}, 1),
		connection: &mountedThreadCreateConnection{key: native, closed: make(chan struct{})},
	}
	releaseMountedThreadCreate(attempt)
	fake.attempts <- attempt
	createCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	created := call(t, handler, http.MethodPost, "/api/v1/workspaces/"+workspace.ID+"/runtime-sessions",
		`{"provider":"codex","cwd":null,"title":"Fresh draft fixture","model":"fixture-model","access_mode":"approval-required"}`,
		ownerToken, func(r *http.Request) { *r = *r.WithContext(createCtx) })
	status(t, created, http.StatusCreated)
	spec := awaitMountedThreadCreate(t, attempt.spec, "fresh draft Create")
	if err := awaitMountedThreadCreate(t, attempt.admitted, "fresh draft Create admission"); err != nil {
		t.Fatal(err)
	}
	row := jsonBody(t, created)
	if spec.ID == "" || spec.ID == native || row["id"] != spec.ID || row["native_thread_id"] != native ||
		row["status"] != "idle" || row["created_by"] != owner.ID || row["workspace_id"] != workspace.ID {
		t.Fatalf("mounted Create returned an unexpected owned Thread: %#v", row)
	}
	const globalPath = "/api/v1/runtime-sessions/"
	threadPath := globalPath + spec.ID
	draftPath := threadPath + "/draft"
	historyPath := threadPath + "/events?after_sequence=0"
	beforeDetail := call(t, handler, http.MethodGet, threadPath, "", ownerToken, nil)
	status(t, beforeDetail, http.StatusOK)
	beforeHistory := call(t, handler, http.MethodGet, historyPath, "", ownerToken, nil)
	status(t, beforeHistory, http.StatusOK)
	if replay := jsonBody(t, beforeHistory); replay["kind"] != "snapshot" || replay["snapshot_sequence"] != float64(2) {
		t.Fatalf("new Thread has unexpected initial history: %#v", replay)
	}

	empty := map[string]any{"revision": float64(0), "draft": nil}
	getDraft := func(token string, want map[string]any) {
		t.Helper()
		got := call(t, handler, http.MethodGet, draftPath, "", token, nil)
		status(t, got, http.StatusOK)
		if body := jsonBody(t, got); !reflect.DeepEqual(body, want) {
			t.Fatalf("GET draft returned %#v, want %#v", body, want)
		}
	}
	getDraft(ownerToken, empty)
	const draftText = "Private unsent fixture text"
	const put = `{"revision":0,"draft":{"text":"` + draftText + `","model_default":true}}`
	want := map[string]any{"revision": float64(1), "draft": map[string]any{
		"text": draftText, "images": []any{}, "context": []any{}, "model": nil,
		"model_default": true, "effort": nil, "access_mode": nil, "fresh_context": false,
	}}
	saved := call(t, handler, http.MethodPut, draftPath, put, ownerToken, nil)
	status(t, saved, http.StatusOK)
	if body := jsonBody(t, saved); !reflect.DeepEqual(body, want) {
		t.Fatalf("saved draft returned %#v, want %#v", body, want)
	}
	getDraft(ownerToken, want)
	getDraft(adminToken, empty)
	status(t, call(t, handler, http.MethodPut, draftPath, `{"revision":0,"draft":{"text":"stale edit"}}`, ownerToken, nil), http.StatusConflict)
	status(t, call(t, handler, http.MethodGet, draftPath, "", outsiderToken, nil), http.StatusForbidden)
	status(t, call(t, handler, http.MethodPut, draftPath, put, outsiderToken, nil), http.StatusForbidden)
	getDraft(ownerToken, want)

	afterDetail := call(t, handler, http.MethodGet, threadPath, "", ownerToken, nil)
	status(t, afterDetail, http.StatusOK)
	afterHistory := call(t, handler, http.MethodGet, historyPath, "", ownerToken, nil)
	status(t, afterHistory, http.StatusOK)
	if beforeDetail.Body.String() != afterDetail.Body.String() || beforeHistory.Body.String() != afterHistory.Body.String() {
		t.Fatal("draft operations changed the created Thread identity or history")
	}

	const detached = "fixture-fresh-draft-detached"
	const stamp = "2025-12-01T00:00:00Z"
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO agent_runtime_sessions
		(id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,native_thread_id)
		VALUES (?,?,'codex','Detached fixture',?,1,?,?,?,'fixture-detached-native')`,
		detached, workspace.ID, root, owner.ID, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	detail := call(t, handler, http.MethodGet, globalPath+detached, "", ownerToken, nil)
	status(t, detail, http.StatusOK)
	if row := jsonBody(t, detail); row["id"] != detached || row["status"] != "closed" {
		t.Fatalf("detached control is not a readable closed Thread: %#v", row)
	}
	assertDetachedDraftAbsent := func() {
		t.Helper()
		status(t, call(t, handler, http.MethodGet, globalPath+detached+"/draft", "", ownerToken, nil), http.StatusNotFound)
		status(t, call(t, handler, http.MethodPut, globalPath+detached+"/draft", put, ownerToken, nil), http.StatusNotFound)
	}
	assertDetachedDraftAbsent()
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO agent_runtime_entities (session_id,kind,entity_id,sequence,payload_json)
		VALUES (?,?,'control',0,'{"phase":"dormant","generation":123}')`, detached, continuationControlKind); err != nil {
		t.Fatal(err)
	}
	assertDetachedDraftAbsent()
	afterMarker := call(t, handler, http.MethodGet, globalPath+detached, "", ownerToken, nil)
	status(t, afterMarker, http.StatusOK)
	if afterMarker.Body.String() != detail.Body.String() {
		t.Fatal("invalid generation changed ordinary detached Thread detail")
	}
	var rows int
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM runtime_composer_drafts WHERE session_id=?", detached).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("detached control wrote a draft: rows=%d error=%v", rows, err)
	}
	if fake.creates.Load() != 1 || fake.resumes.Load() != 0 ||
		attempt.connection.prompts.Load() != 0 || attempt.connection.closes.Load() != 0 {
		t.Fatal("draft operations reached the Thread runtime")
	}
}
