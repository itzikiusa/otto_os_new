package daemon

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/state"
)

type closeAuthorityWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *closeAuthorityWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

type closeAuthorityConnection struct {
	retainedContinuationConnection
	stops atomic.Int32
}

func (c *closeAuthorityConnection) Close() error {
	c.stops.Add(1)
	return nil
}

func TestSavedThreadCloseRechecksGrantAfterWaitingForWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "otto.db")
	seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
			 VALUES ('owner','owner','disabled','Owner',0,'2025-12-01T00:00:00Z')`,
			`INSERT INTO workspaces(id,name,root_path,created_at)
			 VALUES ('ws','Workspace','/fixture/ws','2025-12-01T00:00:00Z')`,
			`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES ('ws','owner','editor')`,
			`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES ('owner','agents','edit')`,
			`INSERT INTO agent_runtime_sessions
			 (id,workspace_id,provider,title,cwd,native_thread_id,closed,created_by,created_at,last_active_at,last_seq,seq_reserved)
			 VALUES ('retained','ws','codex','Saved Thread','/fixture/ws','native-retained',0,'owner',
			         '2025-12-01T00:00:00Z','2025-12-01T00:00:00Z',8,12)`,
		} {
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
		return setThreadFence(context.Background(), tx, "retained", threadFence{"fixture-generation", "ready"})
	})
	store, err := state.OpenExistingProfile(context.Background(), path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	tokens, grants := auth.New(store), access.NewGrantsRepo(store)
	ownerToken, err := tokens.Issue(context.Background(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	const detail = savedClosedThreadsPath + "/retained"
	request := httptest.NewRequest(http.MethodPost, detail+"/close", nil)
	request.Header.Set("Authorization", "Bearer "+ownerToken)
	authorize := savedThreadAuthorization(awsFullAuthContext(tokens), grants)
	actor, err := authorize(request)
	if err != nil || actor.EffectiveUser.ID != "owner" {
		t.Fatalf("initial Close authority was not accepted: %v", err)
	}
	connection := &closeAuthorityConnection{}
	owned := &retainedProvider{SavedThreadResume: SavedThreadResume{
		ID: "retained", Owner: "owner", Workspace: "ws", Provider: "codex", NativeThreadID: "native-retained",
		CWD: "/fixture/ws", AccessMode: "approval-required",
	}, generation: "fixture-generation", connection: connection}
	executor := newSavedThreadExecutor(context.Background(), store, nil, nil)
	t.Cleanup(executor.close)
	executor.live.Store(owned.ID, owned)
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, grants, savedThreadMountOptions{continuation: executor})

	deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	waiting := &closeAuthorityWaitContext{Context: deadline, waiting: make(chan struct{})}
	held, writerDone := make(chan struct{}), make(chan error, 1)
	checkedEarly := make(chan struct{})
	early := errors.New("Close checked authority before acquiring the writer")
	var revoked atomic.Bool
	go func() {
		writerDone <- store.WithWriteScope(deadline, func(scoped context.Context) error {
			close(held)
			select {
			case <-waiting.waiting:
			case <-checkedEarly:
				return early
			case <-scoped.Done():
				return scoped.Err()
			}
			if err := grants.SetGrants(scoped, "owner", []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
				return err
			}
			revoked.Store(true)
			return nil
		})
	}()
	select {
	case <-held:
	case err := <-writerDone:
		t.Fatalf("writer was not acquired: %v", err)
	}
	// WithWriteScope evaluates Done when Close reaches writer admission. The
	// held writer then commits the real grant change before releasing admission.
	err = executor.closeSettledThread(waiting, actor.EffectiveUser, owned.ID, func(scoped context.Context) error {
		if !revoked.Load() {
			close(checkedEarly)
			return early
		}
		_, err := authorize(request.WithContext(scoped))
		return err
	})
	if err := <-writerDone; err != nil {
		t.Fatal(err)
	}
	code, _ := core.AsProblem(err)
	if code != http.StatusForbidden || connection.stops.Load() != 0 {
		t.Fatalf("revoked Close stopped the provider or returned the wrong error: %v", err)
	}
	status(t, call(t, router, http.MethodPost, detail+"/close", "{}", ownerToken, nil), http.StatusForbidden)
	row := call(t, router, http.MethodGet, detail, "", ownerToken, nil)
	status(t, row, http.StatusOK)
	if got := jsonBody(t, row); got["status"] != "idle" || got["last_sequence"] != float64(8) {
		t.Fatalf("revoked Close changed the public row: %#v", got)
	}
	var phase, generation string
	var journalRows int
	if err := store.Reader.QueryRow(`SELECT json_extract(payload_json,'$.phase'),json_extract(payload_json,'$.generation'),
		(SELECT count(*) FROM agent_runtime_entities WHERE session_id='retained' AND kind='go_runtime_event')
		FROM agent_runtime_entities WHERE session_id='retained' AND kind='go_continuation' AND entity_id='control'`).
		Scan(&phase, &generation, &journalRows); err != nil || phase != "ready" || generation != owned.generation || journalRows != 0 {
		t.Fatalf("revoked Close changed the fence or journal: %q %q %d, error %v", phase, generation, journalRows, err)
	}
}
