package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/state"
)

const mountedStopText = "synthetic prompt retained after Stop"

var mountedStopSaved = SavedThreadResume{
	ID: "retained-stop", Owner: "owner", Workspace: "shared", Provider: "codex", NativeThreadID: "owned-native-key",
	CWD: "/fixture/shared", Model: "fixture-model", Effort: "high", AccessMode: "approval-required",
}

type mountedStopConnection struct {
	waiting, interrupted, ack chan struct{}
	resumes, starts           atomic.Int32
	attempts, admitted        atomic.Int32
	closes                    atomic.Int32
}

func (f *mountedStopConnection) Resume(_ context.Context, saved SavedThreadResume, admit func() error) (SavedThreadConnection, error) {
	if f.resumes.Add(1) != 1 || saved != mountedStopSaved {
		return nil, errors.New("unexpected Stop fixture resume")
	}
	if err := admit(); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *mountedStopConnection) NativeThreadID() string { return mountedStopSaved.NativeThreadID }
func (f *mountedStopConnection) Close() error {
	f.closes.Add(1)
	return nil
}

func (f *mountedStopConnection) Start(_ context.Context, text string, admit func() error) (SavedThreadResult, error) {
	if f.starts.Add(1) != 1 || text != mountedStopText {
		return nil, errors.New("unexpected Stop fixture prompt")
	}
	if err := admit(); err != nil {
		return nil, err
	}
	return func(ctx context.Context) (string, error) {
		close(f.waiting)
		select {
		case <-f.interrupted:
			return "", errSavedThreadTurnInterrupted
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}, nil
}

func (f *mountedStopConnection) Interrupt(ctx context.Context, admit func() error) (bool, error) {
	if f.attempts.Add(1) != 1 {
		return false, errors.New("unexpected repeated interrupt on one provider turn")
	}
	if err := admit(); err != nil {
		return false, err
	}
	f.admitted.Add(1)
	close(f.interrupted)
	// Model a provider terminal delivered before the interrupt RPC returns.
	select {
	case <-f.ack:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func TestMountedSavedThreadStopSettlesOnlyTheOwnedTurn(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('owner','owner','disabled','Owner',0,'2025-12-01T00:00:00Z'),
			 ('other','other','disabled','Other',0,'2025-12-01T00:00:00Z');
			 INSERT INTO workspaces(id,name,root_path,created_at) VALUES
			 ('shared','Shared','/fixture/shared','2025-12-01T00:00:00Z');
			 INSERT INTO workspace_members(workspace_id,user_id,role) VALUES ('shared','owner','editor'),('shared','other','editor');
			 INSERT INTO user_feature_grants(user_id,feature,capability) VALUES ('owner','agents','edit'),('other','agents','edit');
			 INSERT INTO agent_runtime_sessions
			 (id,workspace_id,provider,title,cwd,model,effort,native_thread_id,closed,created_by,created_at,last_active_at,last_seq,seq_reserved)
			 VALUES ('retained-stop','shared','codex','Retained','/fixture/shared','fixture-model','high','owned-native-key',1,'owner',
			 '2025-12-01T00:00:00Z','2025-12-01T00:00:00Z',30,30);
			 UPDATE agent_runtime_sessions SET last_turn_status='completed' WHERE id='retained-stop';
			 INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			 ('retained-stop','turn','old-turn',29,'{"id":"old-turn","ordinal":1,"status":"completed","started_at":"2025-12-01T00:01:00Z","completed_at":"2025-12-01T00:02:00Z"}'),
			 ('retained-stop','turn_item','old-item',30,'{"id":"old-item","turn_id":"old-turn","ordinal":1,"status":"completed","type":"user_message","text":"older retained prompt"}');`)
		return err
	})
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens := auth.New(store)
	issue := func(id string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	owner, other := issue("owner"), issue("other")
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	fake := &mountedStopConnection{waiting: make(chan struct{}), interrupted: make(chan struct{}), ack: make(chan struct{})}
	var ack sync.Once
	releaseAck := func() { ack.Do(func() { close(fake.ack) }) }
	defer releaseAck()
	executor := newSavedThreadExecutor(ctx, store, fake, bus)
	t.Cleanup(executor.close)
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, access.NewGrantsRepo(store), savedThreadMountOptions{continuation: executor})
	const thread = savedClosedThreadsPath + "/retained-stop"
	const history = thread + "/events?after_sequence=0"
	const interrupt = thread + "/interrupt"
	stopWithoutWork := func() {
		t.Helper()
		w := call(t, router, http.MethodPost, interrupt, "", owner, nil)
		status(t, w, http.StatusOK)
		if got := jsonBody(t, w); got["interrupted"] != false || got["background_tasks"] != float64(0) {
			t.Fatalf("unexpected idle Stop response: %s", w.Body.String())
		}
	}
	baseline := call(t, router, http.MethodGet, history, "", owner, nil)
	status(t, baseline, http.StatusOK)
	old, _ := jsonBody(t, baseline)["snapshot"].(map[string]any)
	oldTurns, _ := old["turns"].([]any)
	oldItems, _ := old["turn_items"].([]any)
	if len(oldTurns) != 1 || len(oldItems) != 1 {
		t.Fatalf("missing predecessor history: %s", baseline.Body.String())
	}
	stopWithoutWork()
	if fake.resumes.Load() != 0 || fake.starts.Load() != 0 || fake.attempts.Load() != 0 {
		t.Fatal("Stop on the closed predecessor row launched provider work")
	}

	opened := call(t, router, http.MethodPost, thread+"/reopen", "", owner, nil)
	status(t, opened, http.StatusOK)
	row := jsonBody(t, opened)
	if row["id"] != mountedStopSaved.ID || row["native_thread_id"] != mountedStopSaved.NativeThreadID || row["status"] != "idle" ||
		row["last_sequence"] != float64(31) || fake.resumes.Load() != 1 {
		t.Fatalf("Reopen changed retained identity or did not reach idle: %s", opened.Body.String())
	}
	stopWithoutWork()
	if fake.starts.Load() != 0 || fake.attempts.Load() != 0 {
		t.Fatal("idle Stop touched the provider")
	}

	sub := bus.Subscribe()
	defer sub.Close()
	prompt := call(t, router, http.MethodPost, thread+"/prompt", `{"text":"`+mountedStopText+`"}`, owner, nil)
	status(t, prompt, http.StatusAccepted)
	admission := jsonBody(t, prompt)
	turnID, _ := admission["turn_id"].(string)
	if turnID == "" || admission["sequence"] != float64(32) || fake.starts.Load() != 1 {
		t.Fatalf("ordinary prompt did not admit exactly one turn: %s", prompt.Body.String())
	}
	waitMountedStop(t, fake.waiting, "held admitted provider result")
	working := call(t, router, http.MethodGet, history, "", owner, nil)
	status(t, working, http.StatusOK)
	userItem := requireMountedStopSnapshot(t, jsonBody(t, working), turnID, "running", 34, oldTurns[0], oldItems[0])
	current := call(t, router, http.MethodGet, thread, "", owner, nil)
	status(t, current, http.StatusOK)
	visible := jsonBody(t, current)
	meta, _ := visible["meta"].(map[string]any)
	snapshot := jsonBody(t, working)["snapshot"].(map[string]any)
	latest := snapshot["turns"].([]any)[1].(map[string]any)
	_, hasOutcome := visible["last_turn_status"]
	_, hasFailure := visible["last_error_class"]
	if latest["started_at"] == nil || meta["last_turn_started_at"] != latest["started_at"] ||
		meta["last_turn_ended_at"] != nil || !hasOutcome || !hasFailure || visible["last_turn_status"] != nil ||
		visible["last_error_class"] != nil || visible["status"] != "working" {
		t.Fatalf("ordinary detail showed a stale terminal clock for the running turn: %s", current.Body.String())
	}
	status(t, call(t, router, http.MethodPost, interrupt, "", other, nil), http.StatusForbidden)
	if fake.attempts.Load() != 0 || fake.admitted.Load() != 0 {
		t.Fatal("a non-owner reached the native Stop adapter")
	}
	requestCtx, cancelRequest := context.WithTimeout(ctx, 8*time.Second)
	defer cancelRequest()
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- call(t, router, http.MethodPost, interrupt, "", owner, func(request *http.Request) {
			*request = *request.WithContext(requestCtx)
		})
	}()
	waitMountedStop(t, fake.interrupted, "authorized Stop dispatch")
	if fake.attempts.Load() != 1 || fake.admitted.Load() != 1 {
		t.Fatal("Stop did not admit exactly one interrupt on the owned native turn")
	}

	read, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var interval []any
	for {
		frame, err := sub.Recv(read)
		if err != nil {
			t.Fatalf("terminal did not commit while interrupt acknowledgement was still held: %v", err)
		}
		event, ok := frame.(events.AgentRuntimeEvent)
		if !ok {
			continue
		}
		if event.SessionID != mountedStopSaved.ID || event.OwnerID != mountedStopSaved.Owner || event.WorkspaceID != mountedStopSaved.Workspace {
			t.Fatalf("Stop changed event visibility: %#v", event)
		}
		var inner map[string]any
		if err := json.Unmarshal(event.Event, &inner); err != nil {
			t.Fatal(err)
		}
		if inner["sequence"] != float64(32+len(interval)) || inner["session_id"] != mountedStopSaved.ID {
			t.Fatalf("Stop changed event identity or sequence: %#v", inner)
		}
		interval = append(interval, inner)
		if inner["type"] == "turn.terminal" {
			if len(interval) != 6 || inner["turn_id"] != turnID || inner["status"] != "interrupted" {
				t.Fatalf("wrong terminal event for interrupted turn: %#v", inner)
			}
			break
		}
	}
	select {
	case finished := <-response:
		t.Fatalf("Stop returned before fake acknowledgement: %s", finished.Body.String())
	default:
	}
	stopped := call(t, router, http.MethodGet, history, "", owner, nil)
	status(t, stopped, http.StatusOK)
	if after := requireMountedStopSnapshot(t, jsonBody(t, stopped), turnID, "interrupted", 37, oldTurns[0], oldItems[0]); !reflect.DeepEqual(userItem, after) {
		t.Fatalf("Stop changed the accepted user item: before %#v after %#v", userItem, after)
	}
	releaseAck()
	acknowledged := waitMountedStop(t, response, "acknowledged provider Stop")
	status(t, acknowledged, http.StatusOK)
	if got := jsonBody(t, acknowledged); got["interrupted"] != true || got["background_tasks"] != float64(0) {
		t.Fatalf("unexpected working Stop response: %s", acknowledged.Body.String())
	}
	// Wait for the existing keyed settlement lock to release before probing idle Stop.
	settled, cancelSettled := context.WithTimeout(ctx, 4*time.Second)
	defer cancelSettled()
	lock, err := executor.locks.Lock(settled, mountedStopSaved.ID)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	detail := call(t, router, http.MethodGet, thread, "", owner, nil)
	status(t, detail, http.StatusOK)
	if row := jsonBody(t, detail); row["id"] != mountedStopSaved.ID || row["native_thread_id"] != mountedStopSaved.NativeThreadID || row["status"] != "idle" {
		t.Fatalf("interrupted provider did not remain ready on the same thread: %s", detail.Body.String())
	}
	stopWithoutWork()
	replay := call(t, router, http.MethodGet, thread+"/events?after_sequence=31", "", owner, nil)
	status(t, replay, http.StatusOK)
	if got := jsonBody(t, replay); got["kind"] != "events" || got["last_sequence"] != float64(37) || !reflect.DeepEqual(got["events"], interval) {
		t.Fatalf("expected one committed terminal event after Stop: %s", replay.Body.String())
	}
	if fake.resumes.Load() != 1 || fake.starts.Load() != 1 || fake.attempts.Load() != 1 || fake.admitted.Load() != 1 || fake.closes.Load() != 0 ||
		mcpReleaseLedgerWitness(t, store.Reader) != ledger {
		t.Fatal("Stop or the settled retry changed provider custody, added work, or changed the release ledger")
	}
}

func requireMountedStopSnapshot(t *testing.T, replay map[string]any, turnID, want string, sequence float64,
	oldTurn, oldItem any) map[string]any {
	t.Helper()
	snapshot, _ := replay["snapshot"].(map[string]any)
	turns, _ := snapshot["turns"].([]any)
	items, _ := snapshot["turn_items"].([]any)
	if replay["kind"] != "snapshot" || replay["snapshot_sequence"] != sequence || len(turns) != 2 || len(items) != 2 ||
		!reflect.DeepEqual(turns[0], oldTurn) || !reflect.DeepEqual(items[0], oldItem) {
		t.Fatalf("unexpected %s saved projection at %.0f: %#v", want, sequence, snapshot)
	}
	turn, _ := turns[1].(map[string]any)
	user, _ := items[1].(map[string]any)
	id, _ := user["id"].(string)
	if turn["id"] != turnID || turn["status"] != want || turn["ordinal"] != float64(2) || id == "" || user["turn_id"] != turnID ||
		user["ordinal"] != float64(2) || user["type"] != "user_message" || user["text"] != mountedStopText {
		t.Fatalf("wrong turn or user item after %s: %#v %#v", want, turn, user)
	}
	return user
}

func waitMountedStop[T any](t *testing.T, ch <-chan T, stage string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", stage)
		var zero T
		return zero
	}
}
