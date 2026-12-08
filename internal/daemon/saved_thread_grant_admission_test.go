package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/state"
)

// Pause the real grant writer between SQL commit and feature-cache eviction.
// Auth token entries have already been evicted and its mutex has been released.
type retainedGrantInvalidationGate struct {
	owner   string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *retainedGrantInvalidationGate) InvalidateUser(id string) {
	if id == g.owner {
		g.once.Do(func() { close(g.entered) })
		<-g.release
	}
}

type retainedGrantAdmissionFake struct {
	operation string
	entered   chan struct{}
	release   chan struct{}
	writes    atomic.Int32
}

func (f *retainedGrantAdmissionFake) Resume(ctx context.Context, saved SavedThreadResume, admit func() error) (SavedThreadConnection, error) {
	if saved.ID != "retained-grant-thread" || saved.Owner != "grant-race-owner" || saved.Workspace != "grant-race-workspace" ||
		saved.Provider != "codex" || saved.NativeThreadID != "retained-grant-key" || saved.CWD != "/fixture/grant-race" {
		return nil, fmt.Errorf("Resume received unexpected saved identity: %+v", saved)
	}
	if err := admit(); err != nil {
		return nil, err
	}
	if f.operation == "reopen" {
		// Process preparation was admitted. Hold the subsequent native resume
		// checkpoint until the public grant setter has committed the downgrade.
		if err := f.heldAdmission(ctx, admit); err != nil {
			return nil, err
		}
	} else if err := admit(); err != nil {
		return nil, err
	}
	return retainedGrantAdmissionConnection{fake: f}, nil
}

func (f *retainedGrantAdmissionFake) heldAdmission(ctx context.Context, admit func() error) error {
	close(f.entered)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.release:
	}
	if err := admit(); err != nil {
		return err
	}
	f.writes.Add(1)
	return nil
}

type retainedGrantAdmissionConnection struct{ fake *retainedGrantAdmissionFake }

func (c retainedGrantAdmissionConnection) NativeThreadID() string { return "retained-grant-key" }
func (c retainedGrantAdmissionConnection) Close() error           { return nil }

func (c retainedGrantAdmissionConnection) Start(ctx context.Context, _ string, admit func() error) (SavedThreadResult, error) {
	if err := c.fake.heldAdmission(ctx, admit); err != nil {
		return nil, err
	}
	return func(context.Context) (string, error) { return "unexpected admitted write", nil }, nil
}

func TestMountedRetainedThreadRejectsRevokedGrantBeforeCacheEviction(t *testing.T) {
	for _, operation := range []string{"prompt", "reopen"} {
		t.Run(operation, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "otto.db")
			const owner = "grant-race-owner"
			const endpoint = "/api/v1/runtime-sessions/retained-grant-thread"
			seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
				_, err := tx.Exec(`INSERT INTO users (id,username,password_hash,display_name,is_root,created_at) VALUES
				 ('grant-race-owner','grant-race-owner','disabled','Fixture owner',0,'2025-12-01T00:00:00Z'),
				 ('grant-race-admin','grant-race-admin','disabled','Fixture admin',1,'2025-12-01T00:00:00Z');
				 INSERT INTO workspaces (id,name,root_path,created_at) VALUES
				 ('grant-race-workspace','Fixture workspace','/fixture/grant-race','2025-12-01T00:00:00Z');
				 INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ('grant-race-workspace','grant-race-owner','editor');
				 INSERT INTO user_feature_grants (user_id,feature,capability) VALUES ('grant-race-owner','agents','edit');
				 INSERT INTO agent_runtime_sessions
				 (id,workspace_id,provider,title,cwd,model,effort,native_thread_id,closed,created_by,created_at,last_active_at,last_seq,seq_reserved)
				 VALUES ('retained-grant-thread','grant-race-workspace','codex','Retained thread','/fixture/grant-race','fixture-model','high',
				 'retained-grant-key',1,'grant-race-owner','2025-12-01T00:00:00Z','2025-12-01T00:00:00Z',42,42);`)
				return err
			})
			store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			tokens := auth.New(store)
			ownerToken, err := tokens.Issue(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			adminToken, err := tokens.Issue(ctx, "grant-race-admin")
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			fake := &retainedGrantAdmissionFake{operation: operation, entered: make(chan struct{}), release: make(chan struct{})}
			options := privateFixtureBootOptions(t)
			options.SavedThreadProvider = fake
			options.apiOrigin = "http://" + listener.Addr().String()
			app, err := newApplication(ctx, store, options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			handler := app.handler
			body := ""
			if operation == "prompt" {
				status(t, call(t, handler, http.MethodPost, endpoint+"/reopen", "", ownerToken, nil), http.StatusOK)
				body = `{"text":"must not cross revoked admission"}`
			}
			baseline := call(t, handler, http.MethodGet, endpoint+"/events?after_sequence=0", "", adminToken, nil)
			status(t, baseline, http.StatusOK)

			gate := &retainedGrantInvalidationGate{owner: owner, entered: make(chan struct{}), release: make(chan struct{})}
			app.cache.SetGrantInvalidator(gate)
			var resumeGrant, releaseFake sync.Once
			unblockGrant := func() { resumeGrant.Do(func() { close(gate.release) }) }
			unblockFake := func() { releaseFake.Do(func() { close(fake.release) }) }
			defer unblockGrant()
			defer unblockFake()
			result := startRetainedGrantRequest(t, handler, http.MethodPost, endpoint+"/"+operation, body, ownerToken)
			waitRetainedGrantRace(t, fake.entered, "held provider admission")
			changed := startRetainedGrantRequest(t, handler, http.MethodPut, "/api/v1/users/"+owner+"/grants",
				`{"grants":[{"feature":"agents","capability":"view"}]}`, adminToken)
			waitRetainedGrantRace(t, gate.entered, "committed downgrade before cache eviction")
			var durable string
			if err := store.Reader.QueryRowContext(ctx, `SELECT capability FROM user_feature_grants WHERE user_id=? AND feature='agents'`, owner).Scan(&durable); err != nil || durable != "view" {
				t.Fatalf("grant writer did not durably downgrade edit: %q %v", durable, err)
			}
			cached, err := app.grants.CapabilityOf(ctx, identity.User{ID: owner}, access.Agents)
			if err != nil || cached != access.Edit {
				t.Fatalf("fixture did not preserve the old cached edit grant: %v %v", cached, err)
			}
			unblockFake()
			status(t, waitRetainedGrantRace(t, result, "denial before cache eviction"), http.StatusForbidden)
			if fake.writes.Load() != 0 {
				t.Fatal("provider admitted a write after the actor's Edit grant was durably revoked")
			}
			unblockGrant()
			status(t, waitRetainedGrantRace(t, changed, "completed grant update"), http.StatusOK)
			after := call(t, handler, http.MethodGet, endpoint+"/events?after_sequence=0", "", adminToken, nil)
			status(t, after, http.StatusOK)
			if !bytes.Equal(after.Body.Bytes(), baseline.Body.Bytes()) {
				t.Fatalf("revoked %s changed retained history: before %s after %s", operation, baseline.Body.String(), after.Body.String())
			}
			status(t, call(t, handler, http.MethodPost, endpoint+"/"+operation, body, ownerToken, nil), http.StatusForbidden)
		})
	}
}

func startRetainedGrantRequest(t *testing.T, handler http.Handler, method, path, body, token string) <-chan *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	t.Cleanup(cancel)
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		defer cancel()
		response <- call(t, handler, method, path, body, token, func(request *http.Request) {
			*request = *request.WithContext(ctx)
		})
	}()
	return response
}

func waitRetainedGrantRace[T any](t *testing.T, ch <-chan T, stage string) T {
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
