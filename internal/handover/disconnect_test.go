package handover

import (
	"context"
	"otto/internal/sessionmodel"
	"testing"
	"time"
)

func TestAcceptedDeliveryOutlivesOnlyClientCancellation(t *testing.T) {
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
	ctx, cancel := context.WithCancel(context.Background())
	brief := "reviewed"
	if _, e := s.Begin(ctx, u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}, Brief: &brief}); e != nil {
		t.Fatal(e)
	}
	<-entered
	cancel()
	close(release)
	d := delivery(t, m, "sent")
	if d.Brief != brief {
		t.Fatal(d)
	}
}
func TestCloseJoinsOwnedSummaryBeforeItCanPublish(t *testing.T) {
	s, m, u := fixture(t, nil)
	entered := make(chan struct{})
	s.options.Summarize = func(ctx context.Context, _ string, _ string, _ *string, _ time.Duration) (string, error) {
		close(entered)
		<-ctx.Done()
		return "", ctx.Err()
	}
	if _, e := s.Begin(context.Background(), u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}}); e != nil {
		t.Fatal(e)
	}
	<-entered
	s.Close()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.submits) != 0 {
		t.Fatal("canceled summary injected")
	}
	row := m.rows["target"]
	if row.Archived {
		t.Fatal("canceled handover archived target")
	}
}
func TestSourceRejectsShellAndTargetWorkspaceOwnerConflicts(t *testing.T) {
	s, m, u := fixture(t, nil)
	ctx := context.Background()
	for _, change := range []func(){func() { r := m.rows["source"]; r.Kind = sessionmodel.Connection; m.rows["source"] = r }, func() { r := m.rows["source"]; r.Kind = sessionmodel.Agent; r.Provider = "shell"; m.rows["source"] = r }, func() {
		r := m.rows["source"]
		r.Provider = "claude"
		m.rows["source"] = r
		r = m.rows["target"]
		r.WorkspaceID = "other"
		m.rows["target"] = r
	}, func() { r := m.rows["target"]; r.WorkspaceID = "ws"; r.CreatedBy = "foreign"; m.rows["target"] = r }} {
		change()
		if _, e := s.Begin(ctx, u, "source", Request{Target: Target{Kind: "existing_session", SessionID: "target"}}); e == nil {
			t.Fatal("invalid source/target authority admitted")
		}
	}
	if _, e := s.Begin(ctx, u, "source", Request{Target: Target{Kind: "new_agent", Provider: " shell "}}); e == nil {
		t.Fatal("plain shell target admitted")
	}
}
