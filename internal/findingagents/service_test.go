package findingagents

import (
	"context"
	"errors"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/state"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeHost struct {
	mu            sync.Mutex
	spec          []SessionSpec
	head          string
	tests         []string
	provisionErr  error
	session       *string
	evidence      string
	verdict       error
	submitStarted chan struct{}
	blockSubmit   bool
}

func (h *fakeHost) Provision(context.Context, string, string) (string, string, error) {
	return "/owned/worktree", "before", h.provisionErr
}
func (h *fakeHost) Head(context.Context, string) *string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.head == "" {
		return nil
	}
	return ptr(h.head)
}
func (h *fakeHost) TestFiles(context.Context, string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string{}, h.tests...)
}
func (h *fakeHost) Create(_ context.Context, s SessionSpec) *string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.spec = append(h.spec, s)
	return h.session
}
func (h *fakeHost) Submit(ctx context.Context, _, _ string) bool {
	if h.submitStarted != nil {
		select {
		case h.submitStarted <- struct{}{}:
		default:
		}
	}
	if h.blockSubmit {
		<-ctx.Done()
		return false
	}
	return true
}
func (h *fakeHost) Verify(context.Context, string, string) (string, error) {
	return h.evidence, h.verdict
}

type tickClock struct {
	requests chan time.Duration
	ticks    chan struct{}
}

func (c *tickClock) Wait(ctx context.Context, d time.Duration) error {
	select {
	case c.requests <- d:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-c.ticks:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func agentFixture(t *testing.T, h *fakeHost, c *tickClock) (*Service, *findingsrepo.Repository, findingmodel.Finding, identity.User) {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	for _, q := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Private','/owned','2026-01-01T00:00:00Z')`, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','ws','Private','/owned/repo','2026-01-01T00:00:00Z')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('review','repo',0,'2026-01-01T00:00:00Z')`} {
		if _, e = store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	bus, _ := events.NewBus(64)
	t.Cleanup(bus.Close)
	o := Options{Store: store, Events: bus, Host: h, Providers: meta.NewRegistry(nil, meta.Host{}), Environment: []string{"OTTO_DEFAULT_PROVIDER= codex "}}
	if c != nil {
		o.Wait = c.Wait
	}
	s, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close(context.Background()) })
	r := findingsrepo.New(store)
	f, _, e := r.Upsert(ctx, findingsrepo.NewFinding{ReviewID: "review", WorkspaceID: "ws", RepoID: "repo", Title: "Finding", Body: "body", Evidence: "proof", AgentReasoningSummary: "why", Severity: "high", Reviewer: "reviewer", Fingerprint: "one", RunID: "review"})
	if e != nil {
		t.Fatal(e)
	}
	return s, r, f, identity.User{ID: "root", DisplayName: "Human", IsRoot: true}
}
func TestSourceFixAcceptsBestEffortSessionAndPollsOwnedWorktree(t *testing.T) {
	h := &fakeHost{session: ptr("session"), head: "before"}
	c := &tickClock{make(chan time.Duration, 2), make(chan struct{})}
	s, r, f, u := agentFixture(t, h, c)
	got, e := s.Action(context.Background(), u, f.ID, Fix)
	if e != nil || got.Finding.Status != findingmodel.StatusAccepted || got.SessionID == nil {
		t.Fatal(got, e)
	}
	h.mu.Lock()
	spec := h.spec[0]
	h.head = "after"
	h.mu.Unlock()
	if spec.CWD != "/owned/worktree" || spec.Provider != "codex" || spec.Action != "fix" || spec.Prompt != FixPrompt(f) {
		t.Fatal(spec)
	}
	select {
	case d := <-c.requests:
		if d != 5*time.Second {
			t.Fatal(d)
		}
	case <-time.After(time.Second):
		t.Fatal("no owned poll")
	}
	c.ticks <- struct{}{}
	deadline := time.Now().Add(time.Second)
	for {
		got, e := r.GetFull(context.Background(), f.ID)
		if e == nil && got.Status == findingmodel.StatusFixed {
			if got.LinkedCommit == nil || *got.LinkedCommit != "after" {
				t.Fatal(got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(got, e)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestSourceFixFailureStillRecordsIntentAndApprovalBlocksWatcher(t *testing.T) {
	h := &fakeHost{provisionErr: errors.New("not a repo")}
	s, r, f, u := agentFixture(t, h, nil)
	got, e := s.Action(context.Background(), u, f.ID, Fix)
	if e != nil || got.SessionID != nil || got.Finding.Status != findingmodel.StatusAccepted {
		t.Fatal(got, e)
	}
	ev, e := findingsrepo.NewEvents(s.o.Store).ListForFinding(context.Background(), f.ID)
	if e != nil || len(ev) != 1 || ev[0].Kind != "fix_requested" {
		t.Fatal(ev, e)
	}
	gate := true
	if _, e = r.SetFields(context.Background(), f.ID, findingsrepo.FindingPatch{RequiresHumanApproval: &gate}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Action(context.Background(), u, f.ID, Verify); e == nil || e.Error() != "invalid: finding requires human approval before verification" {
		t.Fatal(e)
	}
}
func TestSourceVerifyRequiresStatusWorktreeAndConcreteEvidence(t *testing.T) {
	h := &fakeHost{session: ptr("verify"), evidence: "2 tests passed", head: "fix"}
	s, r, f, u := agentFixture(t, h, nil)
	if _, e := s.Action(context.Background(), u, f.ID, Verify); e == nil {
		t.Fatal("open finding verified")
	}
	if _, e := r.SetStatus(context.Background(), f.ID, findingmodel.StatusAccepted, "Human"); e != nil {
		t.Fatal(e)
	}
	h.verdict = errors.New("no linked test — nothing substantiates the fix; add a regression test first")
	got, e := s.Action(context.Background(), u, f.ID, Verify)
	if e != nil || got.Finding.Status != findingmodel.StatusAccepted || got.Note == nil {
		t.Fatal(got, e)
	}
	if _, e = r.SetFields(context.Background(), f.ID, findingsrepo.FindingPatch{LinkedTest: ptr("tests/regression.rs")}); e != nil {
		t.Fatal(e)
	}
	h.verdict = nil
	got, e = s.Action(context.Background(), u, f.ID, Verify)
	if e != nil || got.Finding.Status != findingmodel.StatusVerified || got.Note == nil || *got.Note != "2 tests passed" || got.Finding.LinkedCommit == nil {
		t.Fatal(got, e)
	}
}
func TestSourceRegressionLexicalTestAndCloseJoinsSubmit(t *testing.T) {
	h := &fakeHost{session: ptr("test"), tests: []string{"tests/old.rs"}, submitStarted: make(chan struct{}, 1), blockSubmit: true}
	c := &tickClock{make(chan time.Duration, 2), make(chan struct{})}
	s, r, f, u := agentFixture(t, h, c)
	if _, e := s.Action(context.Background(), u, f.ID, RegressionTest); e != nil {
		t.Fatal(e)
	}
	select {
	case <-h.submitStarted:
	case <-time.After(time.Second):
		t.Fatal("no submit")
	}
	select {
	case <-c.requests:
	case <-time.After(time.Second):
		t.Fatal("no poll")
	}
	h.mu.Lock()
	h.tests = []string{"tests/old.rs", "tests/z.rs", "tests/a.rs"}
	h.mu.Unlock()
	c.ticks <- struct{}{}
	deadline := time.Now().Add(time.Second)
	for {
		got, e := r.GetFull(context.Background(), f.ID)
		if e == nil && got.LinkedTest != nil {
			if *got.LinkedTest != "tests/a.rs" {
				t.Fatal(got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(got, e)
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Action(context.Background(), u, f.ID, Fix); e == nil {
		t.Fatal("admitted after close")
	}
}

func TestSourceWatchersApprovalAndSixMinuteBound(t *testing.T) {
	h := &fakeHost{head: "after"}
	s, r, f, _ := agentFixture(t, h, nil)
	gate := true
	if _, err := r.SetFields(context.Background(), f.ID, findingsrepo.FindingPatch{RequiresHumanApproval: &gate}); err != nil {
		t.Fatal(err)
	}
	ticks := 0
	s.o.Wait = func(_ context.Context, d time.Duration) error {
		if d != 5*time.Second {
			t.Fatal(d)
		}
		ticks++
		return nil
	}
	s.watchFix(context.Background(), f.ID, "/owned", "before")
	got, err := r.GetFull(context.Background(), f.ID)
	if err != nil || got.LinkedCommit != nil || got.Status != findingmodel.StatusOpen || ticks != 1 {
		t.Fatal(got, err, ticks)
	}
	h.head = "before"
	ticks = 0
	s.watchFix(context.Background(), f.ID, "/owned", "before")
	if ticks != 72 {
		t.Fatal("source six-minute deadline", ticks)
	}
	ticks = 0
	h.tests = []string{"tests/same.rs"}
	s.watchRegression(context.Background(), f.ID, "/owned", []string{"tests/same.rs"})
	if ticks != 72 {
		t.Fatal(ticks)
	}
	got, err = r.GetFull(context.Background(), f.ID)
	if err != nil || got.LinkedTest != nil {
		t.Fatal(got, err)
	}
}
func TestSourceBackgroundSubmissionSurvivesRequestAndRoles(t *testing.T) {
	h := &fakeHost{session: ptr("owned"), submitStarted: make(chan struct{}, 1), blockSubmit: true}
	s, _, f, u := agentFixture(t, h, nil)
	if _, err := s.Action(context.Background(), identity.User{ID: "outsider"}, f.ID, Fix); err == nil {
		t.Fatal("nonmember changed finding")
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := s.Action(ctx, u, f.ID, Fix); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-h.submitStarted:
	case <-time.After(time.Second):
		t.Fatal("background submission vanished with response")
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		t.Fatal("request cancellation closed owner")
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
