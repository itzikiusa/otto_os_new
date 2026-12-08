package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/state"
)

func TestMountedRetainedThreadReopensWithPredecessorTurnTiming(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "otto.db")
	const started = "2025-12-01T00:00:00+00:00"
	const ended = "2025-12-01T00:00:01.123456789+00:00"
	const timing = `{"last_turn_started_at":"` + started + `","last_turn_ended_at":"` + ended + `"}`
	ledger := seedMCPReleaseProfile(t, db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
			VALUES ('owner','owner','disabled','Owner',0,'2025-12-01T00:00:00Z');
			INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('shared','Shared','/fixture/shared','2025-12-01T00:00:00Z');
			INSERT INTO workspace_members(workspace_id,user_id,role) VALUES ('shared','owner','editor');
			INSERT INTO user_feature_grants(user_id,feature,capability) VALUES ('owner','agents','edit');`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_runtime_sessions
			(id,workspace_id,provider,title,cwd,model,effort,native_thread_id,closed,created_by,created_at,last_active_at,last_seq,seq_reserved,last_turn_status,meta)
			VALUES ('retained','shared','codex','Previous runtime','/fixture/shared','fixture-model','high','native-retained',
				1,'owner','2025-12-01T00:00:00Z','2025-12-01T00:00:01Z',40,500,'completed',?)`, timing)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
			VALUES ('retained','provider_thread','thread',1,'{"native_thread_id":"native-retained","updated_at":"2025-12-01T00:00:00Z"}'),
				('retained','turn','old-turn',39,'{"id":"old-turn","ordinal":1,"status":"completed","started_at":"`+started+`","completed_at":"`+ended+`"}'),
				('retained','turn_item','old-item',40,'{"id":"old-item","ordinal":1,"turn_id":"old-turn","type":"assistant_message","text":"old answer","status":"completed"}')`)
		return err
	})
	store, err := state.OpenExistingProfile(ctx, db, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	bus, err := events.NewBus(32)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	fake := &retainedContinuationFake{entered: make(chan struct{}), release: make(chan struct{}), settle: make(chan struct{})}
	close(fake.release)
	executor := newSavedThreadExecutor(ctx, store, fake, bus)
	t.Cleanup(executor.close)
	tokens := auth.New(store)
	owner, err := tokens.Issue(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, access.NewGrantsRepo(store), savedThreadMountOptions{continuation: executor})
	const path = savedClosedThreadsPath + "/retained"
	setMeta := func(raw string) {
		t.Helper()
		if _, err := store.Writer.ExecContext(ctx, "UPDATE agent_runtime_sessions SET meta=? WHERE id='retained'", raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{
		`{"last_turn_started_at":"yesterday"}`,
		`{"last_turn_ended_at":42}`,
		`{"last_turn_ended_at":null}`,
		`{"source":"workflow","last_turn_started_at":"` + started + `"}`,
	} {
		setMeta(raw)
		status(t, call(t, router, http.MethodPost, path+"/reopen", "{}", owner, nil), http.StatusConflict)
		select {
		case <-fake.entered:
			t.Fatal("invalid timing or a workflow reached the provider")
		default:
		}
	}
	var openMarkers int
	if err := store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM agent_runtime_entities
		WHERE session_id='retained' AND kind=?`, continuationControlKind).Scan(&openMarkers); err != nil || openMarkers != 0 {
		t.Fatalf("rejected Reopen wrote a generation: count=%d err=%v", openMarkers, err)
	}
	setMeta(timing)

	opened := call(t, router, http.MethodPost, path+"/reopen", "{}", owner, nil)
	status(t, opened, http.StatusOK)
	row := decodeSavedContinuation(t, opened)
	if row["id"] != "retained" || row["native_thread_id"] != "native-retained" || row["created_by"] != "owner" ||
		row["workspace_id"] != "shared" || row["status"] != "idle" || row["last_sequence"] != float64(501) {
		t.Fatalf("Reopen changed the retained route: %#v", row)
	}
	timingView, _ := row["meta"].(map[string]any)
	if timingView["last_turn_started_at"] != started || timingView["last_turn_ended_at"] != ended {
		t.Fatalf("Reopen changed the preceding timing display: %#v", timingView)
	}
	select {
	case <-fake.entered:
	default:
		t.Fatal("Reopen bypassed the admitted retained transport")
	}

	sub := bus.Subscribe()
	defer sub.Close()
	prompt := call(t, router, http.MethodPost, path+"/prompt", `{"text":"timing fixture prompt"}`, owner, nil)
	status(t, prompt, http.StatusAccepted)
	admission := decodeSavedContinuation(t, prompt)
	turnID, _ := admission["turn_id"].(string)
	if turnID == "" || turnID == "old-turn" || admission["sequence"] != float64(502) || fake.prompts.Load() != 1 {
		t.Fatalf("first continued Prompt was not admitted on the retained generation: %#v", admission)
	}
	close(fake.settle)
	wait, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for {
		frame, err := sub.Recv(wait)
		if err != nil {
			t.Fatal(err)
		}
		event, ok := frame.(events.AgentRuntimeEvent)
		if !ok {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Event, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["type"] == "turn.terminal" {
			if event.SessionID != "retained" || event.WorkspaceID != "shared" || event.OwnerID != "owner" ||
				payload["turn_id"] != turnID || payload["status"] != "completed" {
				t.Fatalf("unexpected terminal event: %+v", event)
			}
			break
		}
	}
	history := call(t, router, http.MethodGet, path+"/events?after_sequence=0", "", owner, nil)
	status(t, history, http.StatusOK)
	for _, expected := range []string{`"native_thread_id":"native-retained"`, `"text":"old answer"`, `"text":"fixture reply to timing fixture prompt"`} {
		if !strings.Contains(history.Body.String(), expected) {
			t.Fatalf("same-thread history missing %s: %s", expected, history.Body.String())
		}
	}
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("retained timing support changed the release ledger")
	}
}
