package daemon

import (
	"context"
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
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type createPublicationWaitContext struct {
	context.Context
	publishing atomic.Bool
	waiting    chan struct{}
	once       sync.Once
}

func (c *createPublicationWaitContext) Done() <-chan struct{} {
	if c.publishing.Load() {
		c.once.Do(func() { close(c.waiting) })
	}
	return c.Context.Done()
}

type createPublicationHeldStarter struct {
	*mountedThreadCreateProvider
	wait *createPublicationWaitContext
}

func (s createPublicationHeldStarter) Create(_ context.Context, spec SavedThreadCreateSpec, admit func() error) (SavedThreadConnection, error) {
	// The fake's held wait must not trigger the publication barrier itself.
	connection, err := s.mountedThreadCreateProvider.Create(s.wait.Context, spec, admit)
	if err == nil {
		s.wait.publishing.Store(true)
	}
	return connection, err
}

func TestFreshThreadCreateRechecksGrantAfterWaitingToPublish(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	owner, err := identity.New(store).Create(ctx, "publication-owner", "unused-private-password", "Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	workspaceRepo := workspaces.New(store)
	workspace, err := workspaceRepo.Create(ctx, "Private publication fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaceRepo.SetMember(ctx, workspace.ID, owner.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	tokens, grants := auth.New(store), access.NewGrantsRepo(store)
	setGrant := func(ctx context.Context, capability access.Capability) error {
		return grants.SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.Agents, Capability: capability}})
	}
	if err := setGrant(ctx, access.Edit); err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+workspace.ID+"/runtime-sessions", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	authorize := savedThreadAuthorization(awsFullAuthContext(tokens), grants)
	if _, err := authorize(request); err != nil {
		t.Fatalf("initial publication fixture authority: %v", err)
	}

	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	waiting := &createPublicationWaitContext{Context: deadline, waiting: make(chan struct{})}
	starter := createPublicationHeldStarter{mountedThreadCreateProvider: &mountedThreadCreateProvider{
		attempts: make(chan *mountedThreadCreateAttempt, 1),
	}, wait: waiting}
	attempt := &mountedThreadCreateAttempt{
		spec: make(chan SavedThreadCreateSpec, 1), admitted: make(chan error, 1), release: make(chan struct{}),
		connection: &mountedThreadCreateConnection{key: "publication-native-key", closed: make(chan struct{})},
	}
	starter.attempts <- attempt
	executor := newSavedThreadExecutor(ctx, store, nil, nil)
	t.Cleanup(executor.close)
	checkedEarly := make(chan struct{})
	var revoked, early atomic.Bool
	var checks atomic.Int32
	result, finished := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(finished)
		_, err := executor.createThread(waiting, starter, owner, workspace.ID, workspace.RootPath,
			installedThreadCreateInput{Provider: "codex"}, func(root, cwd string) error {
				if root != workspace.RootPath || cwd != root {
					return errors.New("publication fixture changed its working directory")
				}
				return nil
			}, func(scoped context.Context) error {
				checks.Add(1)
				if waiting.publishing.Load() && !revoked.Load() && early.CompareAndSwap(false, true) {
					close(checkedEarly)
				}
				_, err := authorize(request.WithContext(scoped))
				return err
			})
		result <- err
	}()
	defer func() { cancel(); <-finished }()
	select {
	case err := <-attempt.admitted:
		if err != nil || checks.Load() != 3 {
			t.Fatalf("fake did not pass preflight and both admissions: %d checks, error %v", checks.Load(), err)
		}
	case err := <-result:
		t.Fatalf("Create returned before the provider was held: %v", err)
	case <-deadline.Done():
		t.Fatal("Create did not reach the held private provider")
	}
	spec := <-attempt.spec
	if err := store.WithWriteScope(deadline, func(scoped context.Context) error {
		close(attempt.release)
		select {
		case <-waiting.waiting:
		case <-checkedEarly:
		case <-scoped.Done():
			return scoped.Err()
		}
		if err := setGrant(scoped, access.View); err != nil {
			return err
		}
		revoked.Store(true)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err = <-result
	code, _ := core.AsProblem(err)
	if early.Load() || checks.Load() != 4 || code != http.StatusForbidden || attempt.connection.closes.Load() != 1 {
		t.Fatalf("grant revocation did not refuse publication and reap the connection: %d checks, %d closes, error %v",
			checks.Load(), attempt.connection.closes.Load(), err)
	}
	if _, ok := executor.live.Load(spec.ID); ok {
		t.Fatal("refused publication retained a live generation")
	}
	var rows, entities int
	if err := store.Reader.QueryRow(`SELECT
		(SELECT count(*) FROM agent_runtime_sessions),
		(SELECT count(*) FROM agent_runtime_entities)`).Scan(&rows, &entities); err != nil || rows != 0 || entities != 0 {
		t.Fatalf("refused publication persisted thread or projection rows: %d %d, error %v", rows, entities, err)
	}
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, grants)
	const global = "/api/v1/runtime-sessions"
	list := call(t, router, http.MethodGet, global, "", token, nil)
	status(t, list, http.StatusOK)
	if list.Body.String() != "[]" {
		t.Fatal("refused publication became visible in the mounted list")
	}
	status(t, call(t, router, http.MethodGet, global+"/"+spec.ID, "", token, nil), http.StatusNotFound)
}
