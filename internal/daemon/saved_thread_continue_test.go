package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/state"
)

type retainedContinuationFake struct {
	entered chan struct{}
	release chan struct{}
	settle  chan struct{}
	prompts atomic.Int32
}

type retainedContinuationConnection struct{ fake *retainedContinuationFake }

func (f *retainedContinuationFake) Resume(ctx context.Context, saved SavedThreadResume, admit func() error) (SavedThreadConnection, error) {
	if saved.ID != "retained" || saved.Owner != "owner" || saved.Workspace != "shared" ||
		saved.NativeThreadID != "native-retained" || saved.Provider != "codex" ||
		saved.CWD != "/fixture/shared" || saved.Model != "fixture-model" || saved.Effort != "high" ||
		saved.AccessMode != "approval-required" {
		panic("continuation received different saved routing options")
	}
	close(f.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.release:
	}
	if err := admit(); err != nil {
		return nil, err
	}
	return retainedContinuationConnection{f}, nil
}

func (c retainedContinuationConnection) NativeThreadID() string { return "native-retained" }
func (c retainedContinuationConnection) Close() error           { return nil }
func (c retainedContinuationConnection) Start(_ context.Context, text string, admit func() error) (SavedThreadResult, error) {
	if err := admit(); err != nil {
		return nil, err
	}
	c.fake.prompts.Add(1)
	return func(ctx context.Context) (string, error) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-c.fake.settle:
			return "fixture reply to " + text, nil
		}
	}, nil
}

func TestMountedSavedThreadContinuation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	stamp := "2025-12-01T00:00:00Z"
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
			 VALUES ('owner','owner','disabled','Owner',0,'` + stamp + `'),('other','other','disabled','Other',0,'` + stamp + `')`,
			`INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('shared','Shared','/fixture/shared','` + stamp + `')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES ('shared','owner','editor'),('shared','other','editor')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES ('owner','agents','edit'),('other','agents','edit')`,
			`INSERT INTO agent_runtime_sessions
			  (id,workspace_id,provider,title,cwd,model,effort,native_thread_id,closed,created_by,created_at,last_active_at,last_seq,seq_reserved)
			  VALUES ('retained','shared','codex','Saved thread','/fixture/shared','fixture-model','high','native-retained',1,'owner','` + stamp + `','` + stamp + `',40,500)`,
			`INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			  ('retained','provider_thread','thread',1,'{"native_thread_id":"native-retained","updated_at":"2025-12-01T00:00:00Z"}'),
			  ('retained','turn','old-turn',39,'{"id":"old-turn","ordinal":1,"status":"completed","started_at":null,"completed_at":null}'),
			  ('retained','turn_item','old-item',40,'{"id":"old-item","ordinal":1,"turn_id":"old-turn","status":"completed","type":"assistant_message","text":"old saved reply","message_id":"old-item","streaming":false,"updated_at":"2025-12-01T00:00:00Z"}')`,
		} {
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
		return nil
	})
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens := auth.New(store)
	grants := access.NewGrantsRepo(store)
	owner, err := tokens.Issue(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	other, err := tokens.Issue(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := savedClosedThreadsPath + "/retained"
	text := `{"text":"ordinary continuation","delivery":"queue"}`
	baseline := newRouter()
	mountSavedClosedThreads(baseline, store, tokens, grants)
	status(t, call(t, baseline, http.MethodPost, endpoint+"/reopen", "{}", owner, nil), http.StatusNotFound)
	status(t, call(t, baseline, http.MethodPost, endpoint+"/close", "", owner, nil), http.StatusNotFound)
	passive := call(t, baseline, http.MethodGet, endpoint, "", owner, nil)
	status(t, passive, http.StatusOK)
	if got := decodeSavedContinuation(t, passive)["lifecycle_actions"]; !reflect.DeepEqual(got, map[string]any{"delete": false, "close": false, "reopen": false, "queue_delivery": false}) {
		t.Fatalf("passive lifecycle actions = %#v", got)
	}
	status(t, call(t, baseline, http.MethodPost, endpoint+"/prompt", text, owner, nil), http.StatusNotFound)

	fake := &retainedContinuationFake{entered: make(chan struct{}), release: make(chan struct{}), settle: make(chan struct{})}
	options := privateFixtureBootOptions(t)
	options.SavedThreadProvider = fake
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	options.apiOrigin = "http://" + listener.Addr().String()
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	router, bus := app.handler, app.eventBus
	status(t, call(t, router, http.MethodPost, endpoint+"/reopen", "{}", other, nil), http.StatusForbidden)
	mcp, err := tokens.IssueMCPToken(ctx, "owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, router, http.MethodPost, endpoint+"/reopen", "{}", mcp, nil), http.StatusForbidden)
	reopen := make(chan *httptest.ResponseRecorder, 1)
	request := httptest.NewRequest(http.MethodPost, endpoint+"/reopen", nil)
	request.Header.Set("Authorization", "Bearer "+owner)
	request.Host = "localhost"
	request.RemoteAddr = "127.0.0.1:32123"
	go func() {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, request)
		reopen <- w
	}()
	select {
	case <-fake.entered:
	case <-time.After(4 * time.Second):
		t.Fatal("old path: mounted Reopen did not reach the held resume")
	}
	status(t, call(t, router, http.MethodPost, endpoint+"/prompt", text, owner, nil), http.StatusConflict)
	status(t, call(t, router, http.MethodPost, endpoint+"/prompt", text, other, nil), http.StatusForbidden)
	if fake.prompts.Load() != 0 {
		t.Fatal("a turn was admitted during held resume")
	}
	close(fake.release)
	select {
	case w := <-reopen:
		status(t, w, http.StatusOK)
		detail := decodeSavedContinuation(t, w)
		if got := detail["lifecycle_actions"]; !reflect.DeepEqual(got, map[string]any{"delete": false, "queue_delivery": false}) {
			t.Fatalf("active lifecycle actions = %#v", got)
		}
		for k, v := range map[string]any{"id": "retained", "created_by": "owner", "workspace_id": "shared", "native_thread_id": "native-retained", "status": "idle"} {
			if detail[k] != v {
				t.Fatalf("reopen changed %s: %v", k, detail[k])
			}
		}
	case <-time.After(4 * time.Second):
		t.Fatal("reopen did not finish after acknowledged resume")
	}

	status(t, call(t, router, http.MethodPost, endpoint+"/prompt",
		`{"text":"do not route","fresh_context":true}`, owner, nil), http.StatusBadRequest)
	sub := bus.Subscribe()
	defer sub.Close()
	w := call(t, router, http.MethodPost, endpoint+"/prompt", text, owner, nil)
	status(t, w, http.StatusAccepted)
	admission := decodeSavedContinuation(t, w)
	turnID, _ := admission["turn_id"].(string)
	if turnID == "" || turnID == "old-turn" || admission["sequence"] != float64(502) {
		t.Fatalf("invalid prompt admission: %#v", admission)
	}
	status(t, call(t, router, http.MethodPost, endpoint+"/prompt", text, owner, nil), http.StatusConflict)
	if fake.prompts.Load() != 1 {
		t.Fatal("second prompt reached the admitted generation")
	}
	close(fake.settle)
	replayCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var interval []any
	for {
		frame, err := sub.Recv(replayCtx)
		if err != nil {
			t.Fatal(err)
		}
		ev, ok := frame.(events.AgentRuntimeEvent)
		if !ok {
			continue
		}
		if ev.SessionID != "retained" || ev.OwnerID != "owner" || ev.WorkspaceID != "shared" {
			t.Fatalf("wrong event envelope: %#v", ev)
		}
		var inner map[string]any
		if err := json.Unmarshal(ev.Event, &inner); err != nil {
			t.Fatal(err)
		}
		if inner["sequence"] != float64(502+len(interval)) {
			t.Fatalf("event sequence %v", inner["sequence"])
		}
		interval = append(interval, inner)
		if inner["type"] == "turn.terminal" {
			if inner["turn_id"] != turnID || inner["status"] != "completed" {
				t.Fatalf("unexpected terminal event %#v", inner)
			}
			break
		}
	}
	w = call(t, router, http.MethodGet, endpoint+"/events?after_sequence=501", "", owner, nil)
	status(t, w, http.StatusOK)
	if got := decodeSavedContinuation(t, w); got["kind"] != "events" || !reflect.DeepEqual(got["events"], interval) {
		t.Fatalf("persisted HTTP replay differs from committed live events: %#v", got)
	}
	status(t, call(t, router, http.MethodGet, endpoint+"/events?after_sequence=501", "", other, nil), http.StatusForbidden)
	w = call(t, router, http.MethodGet, endpoint+"/events?before_turn_ordinal=2&limit_turns=1", "", owner, nil)
	status(t, w, http.StatusOK)
	older := decodeSavedContinuation(t, w)["snapshot"].(map[string]any)
	items := older["turn_items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != "old-item" {
		t.Fatal("exclusive older page lost its original saved item")
	}
	var count int
	if err := store.Reader.QueryRow(`SELECT COUNT(*) FROM agent_runtime_sessions`).Scan(&count); err != nil || count != 1 || fake.prompts.Load() != 1 {
		t.Fatalf("created another thread or prompt: count %d, prompts %d, err %v", count, fake.prompts.Load(), err)
	}
	app.Close()
	restarted := newRouter()
	mountSavedClosedThreads(restarted, store, tokens, grants)
	w = call(t, restarted, http.MethodGet, endpoint, "", owner, nil)
	status(t, w, http.StatusOK)
	if detail := decodeSavedContinuation(t, w); detail["status"] != "dormant" || detail["native_thread_id"] != "native-retained" {
		t.Fatalf("read after clean shutdown changed retained identity: %#v", detail)
	}
	w = call(t, restarted, http.MethodGet, endpoint+"/events?after_sequence=501", "", owner, nil)
	status(t, w, http.StatusOK)
	if got := decodeSavedContinuation(t, w); !reflect.DeepEqual(got["events"], interval) {
		t.Fatal("persisted journal changed on reader replacement")
	}
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("continuation changed the predecessor migration ledger")
	}
}

func decodeSavedContinuation(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
