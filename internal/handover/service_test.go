package handover

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"sync"
	"testing"
	"time"
)

type fixtureManager struct {
	mu        sync.Mutex
	rows      map[string]sessionmodel.Session
	submits   []string
	submitErr error
	archived  []string
}

func (m *fixtureManager) Get(_ context.Context, id string) (sessionmodel.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.rows[id]
	if !ok {
		return v, errors.New("missing")
	}
	v.Meta = append([]byte(nil), v.Meta...)
	return v, nil
}
func (m *fixtureManager) UpdateMeta(_ context.Context, id string, p json.RawMessage) (sessionmodel.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.rows[id]
	a, b := map[string]any{}, map[string]any{}
	json.Unmarshal(v.Meta, &a)
	json.Unmarshal(p, &b)
	for k, x := range b {
		a[k] = x
	}
	v.Meta, _ = json.Marshal(a)
	m.rows[id] = v
	return v, nil
}
func (m *fixtureManager) Archive(_ context.Context, id string) (sessionmodel.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.rows[id]
	v.Archived = true
	m.rows[id] = v
	m.archived = append(m.archived, id)
	return v, nil
}
func (m *fixtureManager) SubmitText(_ context.Context, id, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.submits = append(m.submits, id+":"+text)
	return m.submitErr
}

type fixtureAuthority struct{}

func (fixtureAuthority) Editor(context.Context, identity.User, string) error { return nil }
func (fixtureAuthority) Owner(_ context.Context, u identity.User, s sessionmodel.Session) error {
	if u.ID != s.CreatedBy {
		return errors.New("owner denied")
	}
	return nil
}
func fixture(t *testing.T, ready func(context.Context, string) error) (*Service, *fixtureManager, identity.User) {
	t.Helper()
	m := &fixtureManager{rows: map[string]sessionmodel.Session{}}
	for _, id := range []string{"source", "target"} {
		m.rows[id] = sessionmodel.Session{ID: id, WorkspaceID: "ws", Kind: sessionmodel.Agent, Provider: "claude", Title: id, CWD: t.TempDir(), CreatedBy: "owner", Meta: json.RawMessage(`{}`)}
	}
	if ready == nil {
		ready = func(context.Context, string) error { return nil }
	}
	s, e := New(Options{Lifecycle: context.Background(), Manager: m, Authority: fixtureAuthority{}, Create: func(context.Context, identity.User, sessionmodel.Session, string, string) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, errors.New("not selected")
	}, Gather: func(context.Context, sessionmodel.Session) (string, error) { return "prior work", nil }, Git: func(context.Context, sessionmodel.Session) (string, error) { return "Branch: main\n", nil }, Summarize: func(context.Context, string, string, *string, time.Duration) (string, error) { return "summary", nil }, WaitReady: ready, Notice: func(string, string, string) {}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s, m, identity.User{ID: "owner"}
}
func delivery(t *testing.T, m *fixtureManager, state string) Delivery {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		v, _ := m.Get(context.Background(), "target")
		var x struct {
			Handover Delivery `json:"handover"`
		}
		json.Unmarshal(v.Meta, &x)
		if x.Handover.State == state {
			return x.Handover
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %s: %s", state, v.Meta)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestReviewedDeliveryPersistsBeforeInjectionAndArchivesOnlyAfterAcknowledgement(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	s, m, u := fixture(t, func(ctx context.Context, _ string) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	brief, focus := " reviewed brief ", " next step "
	out, e := s.Begin(context.Background(), u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}, Brief: &brief, Focus: &focus, ArchiveSource: boolp(true)})
	if e != nil {
		t.Fatal(e)
	}
	var initial struct {
		Handover Delivery `json:"handover"`
	}
	json.Unmarshal(out.Meta, &initial)
	if initial.Handover.State != "preparing" {
		t.Fatal(string(out.Meta))
	}
	<-entered
	d := delivery(t, m, "awaiting_target")
	if d.Brief != "reviewed brief" {
		t.Fatal(d)
	}
	m.mu.Lock()
	if len(m.submits) != 0 || len(m.archived) != 0 {
		t.Fatal("injected/archived before readiness")
	}
	m.mu.Unlock()
	if _, e = s.Begin(context.Background(), u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}, Brief: &brief}); e == nil {
		t.Fatal("duplicate target claim")
	}
	close(release)
	d = delivery(t, m, "sent")
	waitReleased(t, s, "target")
	if _, e = s.Retry(context.Background(), u, "target", d.ID); e == nil {
		t.Fatal("sent delivery retried")
	}
	if _, e = s.Acknowledge(context.Background(), u, "target", d.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Acknowledge(context.Background(), u, "target", d.ID); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.archived) != 1 || len(m.submits) != 1 {
		t.Fatal(m.archived, m.submits)
	}
}
func TestFailedDeliveryRetryKeepsBriefAndUsesNewDeliveryID(t *testing.T) {
	s, m, u := fixture(t, nil)
	m.submitErr = errors.New("blocked")
	brief := "preserved"
	_, e := s.Begin(context.Background(), u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}, Brief: &brief})
	if e != nil {
		t.Fatal(e)
	}
	first := delivery(t, m, "failed")
	waitReleased(t, s, "target")
	m.mu.Lock()
	m.submitErr = nil
	m.mu.Unlock()
	if _, e = s.Retry(context.Background(), u, "target", "stale"); e == nil {
		t.Fatal("stale retry")
	}
	if _, e = s.Retry(context.Background(), u, "target", first.ID); e != nil {
		t.Fatal(e)
	}
	next := delivery(t, m, "sent")
	if next.ID == first.ID || next.Brief != brief {
		t.Fatal(first, next)
	}
}
func TestCloseCancelsAndJoinsAcceptedWorkerAndRejectsLateCalls(t *testing.T) {
	entered := make(chan struct{})
	s, m, u := fixture(t, func(ctx context.Context, _ string) error { close(entered); <-ctx.Done(); return ctx.Err() })
	b := "brief"
	_, e := s.Begin(context.Background(), u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}, Brief: &b})
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	s.Close()
	m.mu.Lock()
	if len(m.submits) != 0 {
		t.Fatal("submit after cancellation")
	}
	m.mu.Unlock()
	if _, e = s.Brief(context.Background(), u, "source", BriefRequest{}); e == nil {
		t.Fatal("late brief admitted")
	}
}
func TestBriefSourceFallbackAndFastModel(t *testing.T) {
	s, _, u := fixture(t, nil)
	var model *string
	s.options.Summarize = func(_ context.Context, p, cwd string, m *string, d time.Duration) (string, error) {
		model = m
		if d != 120*time.Second {
			t.Fatal(d)
		}
		return "", errors.New("unavailable")
	}
	out, e := s.Brief(context.Background(), u, "source", BriefRequest{Fast: boolp(true)})
	if e != nil || !out.Fallback || !out.HadContext || model == nil || *model != "haiku" {
		t.Fatal(out, e, model)
	}
	s.options.Gather = func(context.Context, sessionmodel.Session) (string, error) { return "", nil }
	s.options.Git = func(context.Context, sessionmodel.Session) (string, error) { return "", nil }
	out, e = s.Brief(context.Background(), u, "source", BriefRequest{})
	if e != nil || out.Brief != "" || out.Fallback || out.HadContext {
		t.Fatal(out, e)
	}
}
func boolp(v bool) *bool { return &v }

func TestSavedDeliveryUsesSourceRequiredFieldsAndExactNames(t *testing.T) {
	good := `{"id":"d","source_id":"source","Source_id":"wrong","state":"sent","brief":"b","focus":"","archive_source":false,"include_git":true,"fast":false,"updated_at":"2026-01-01T00:00:00Z"}`
	row := sessionmodel.Session{Meta: json.RawMessage(`{"handover":` + good + `}`)}
	d, e := parseDelivery(row, "invalid")
	if e != nil || d.SourceID != "source" {
		t.Fatal(d, e)
	}
	row.Meta = json.RawMessage(`{"handover":{"id":"d","source_id":"source","state":"sent"}}`)
	if _, e = parseDelivery(row, "invalid"); e == nil {
		t.Fatal("missing required source delivery fields accepted")
	}
}

func waitReleased(t *testing.T, s *Service, id string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		held := s.claims[id]
		s.mu.Unlock()
		if !held {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("delivery claim remained held after terminal state")
		}
		time.Sleep(time.Millisecond)
	}
}
