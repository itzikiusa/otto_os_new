package livetail

import (
	"context"
	"database/sql"
	"os"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workgraph"
	"otto/internal/workgraph/artifacts"
	"path/filepath"
	"testing"
	"time"
)

func serviceFixture(t *testing.T) (*Service, *events.Bus, sessionmodel.Session, string) {
	s, b, r, p, _ := serviceGraphFixture(t)
	return s, b, r, p
}
func serviceGraphFixture(t *testing.T) (*Service, *events.Bus, sessionmodel.Session, string, *workgraph.Service) {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	store, e := state.Open(ctx, filepath.Join(dir, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	manager := sessionmanager.New(sessionsrepo.New(store), bus, meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }}), sessionmanager.Options{DataDir: dir, Home: t.TempDir(), Isolated: true})
	if err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('synthetic-workspace','fixture','/private','2026-01-01T00:00:00Z')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	graph := workgraph.New(workgraph.NewRepo(store), bus)
	mirror, e := artifacts.New(ctx, graph)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mirror.Close)
	s, e := New(Options{Mirror: mirror, Shutdown: ctx, Manager: manager, Events: bus, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	row := sessionmodel.Session{ID: "synthetic-session", WorkspaceID: "synthetic-workspace", Provider: "claude", CWD: t.TempDir()}
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	os.WriteFile(path, []byte("{\"type\":\"user\",\"message\":{\"content\":\"first\"}}\n"), 0600)
	return s, bus, row, path, graph
}
func TestRealTailPageAppendAndStop(t *testing.T) {
	s, bus, row, path := serviceFixture(t)
	sub := bus.SubscribeSocket()
	defer sub.Close()
	s.Touch(row, transcript.ProviderClaude, path)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	page := s.Page(ctx, row.ID, transcript.ProviderClaude, path, nil, 60, true)
	if page == nil || len(page.Turns) != 1 {
		t.Fatalf("initial page %+v", page)
	}
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	f.WriteString("{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"new answer\"}]}}\n")
	f.Close()
	item, e := sub.Recv(ctx)
	if e != nil {
		t.Fatal(e)
	}
	event, ok := item.Frame.Event().(events.TranscriptAppended)
	if !ok || len(event.Turns) != 1 || event.SessionID != row.ID {
		t.Fatalf("delta %+v", item.Frame.Event())
	}
	s.Stop(row.ID)
	if s.Page(ctx, row.ID, transcript.ProviderClaude, path, nil, 60, false) != nil {
		t.Fatal("stopped page retained")
	}
}
func TestChangedTranscriptIdentityAndFailedInitialSettles(t *testing.T) {
	s, _, row, path := serviceFixture(t)
	s.Touch(row, transcript.ProviderClaude, path)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if s.Page(ctx, row.ID, transcript.ProviderClaude, path, nil, 60, true) == nil {
		t.Fatal("missing initial")
	}
	other := filepath.Join(t.TempDir(), "replacement.jsonl")
	os.WriteFile(other, []byte("{}\n"), 0600)
	s.Touch(row, transcript.ProviderClaude, other)
	if s.Page(ctx, row.ID, transcript.ProviderClaude, path, nil, 60, false) != nil {
		t.Fatal("stale generation page")
	}
	if s.Page(ctx, row.ID, transcript.ProviderClaude, other, nil, 60, true) == nil {
		t.Fatal("replacement not settled")
	}
	missing := filepath.Join(t.TempDir(), "missing.jsonl")
	s.Touch(row, transcript.ProviderClaude, missing)
	start := time.Now()
	if s.Page(ctx, row.ID, transcript.ProviderClaude, missing, nil, 60, true) != nil {
		t.Fatal("failed initial invented fold")
	}
	if time.Since(start) > time.Second {
		t.Fatal("failed initial did not release reader")
	}
}

func TestLiveArtifactPublishesAndMirrorsActualItem(t *testing.T) {
	s, bus, row, path, graph := serviceGraphFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	item, err := graph.Record(ctx, workgraph.WorkItemUpsert{WorkspaceID: row.WorkspaceID, Kind: workgraph.KindSession, SourceID: row.ID, Title: "session", Status: workgraph.StatusRunning, OwnerKind: workgraph.ActorUser, RiskLevel: workgraph.RiskMedium})
	if err != nil {
		t.Fatal(err)
	}
	sub := bus.SubscribeSocket()
	defer sub.Close()
	s.Touch(row, transcript.ProviderClaude, path)
	if s.Page(ctx, row.ID, transcript.ProviderClaude, path, nil, 60, true) == nil {
		t.Fatal("initial fold")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"write","name":"Write","input":{"file_path":"/private/live-report.md","content":"fixture"}}]}}` + "\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	for {
		v, err := sub.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if e, ok := v.Frame.Event().(events.ArtifactAdded); ok {
			if e.SessionID != row.ID {
				t.Fatal(e)
			}
			break
		}
	}
	for {
		arts, err := graph.Repo().ArtifactsFor(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(arts) == 1 {
			if arts[0].Reference == nil || *arts[0].Reference != "/private/live-report.md" {
				t.Fatal(arts)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("live artifact not persisted")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
