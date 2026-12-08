package artifacts

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workgraph"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }
func fixture(t *testing.T) (*Mirror, *state.Store, *workgraph.Service, sessionmodel.Session, workgraph.WorkItem) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "mirror.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	e = s.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','W','/private','2026-01-01T00:00:00+00:00')")
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(32)
	t.Cleanup(bus.Close)
	svc := workgraph.New(workgraph.NewRepo(s), bus)
	item, e := svc.Record(ctx, workgraph.WorkItemUpsert{WorkspaceID: "w", Kind: workgraph.KindSession, SourceID: "s", Title: "session", Status: workgraph.StatusRunning, OwnerKind: workgraph.ActorUser, RiskLevel: workgraph.RiskMedium})
	if e != nil {
		t.Fatal(e)
	}
	mirror, e := New(ctx, svc)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mirror.Close)
	return mirror, s, svc, sessionmodel.Session{ID: "s", WorkspaceID: "w"}, item
}
func await(t *testing.T, fn func() bool) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for !fn() {
		if time.Now().After(end) {
			t.Fatal("mirror deadline")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func TestSourceSingleAndBatchMirrorMappingIdempotence(t *testing.T) {
	m, _, svc, row, item := fixture(t)
	ctx := context.Background()
	a := transcript.Artifact{ID: "a", Kind: transcript.ArtifactPR, Label: "PR", Path: ptr("path-wins"), URL: ptr("url-loses"), TurnID: "turn"}
	m.Register(ctx, row, a)
	m.Register(ctx, row, a)
	arts, e := svc.Repo().ArtifactsFor(ctx, item.ID)
	if e != nil || len(arts) != 1 || arts[0].Kind != workgraph.ArtifactPR || arts[0].Reference == nil || *arts[0].Reference != "path-wins" {
		t.Fatal(arts, e)
	}
	var payload transcript.Artifact
	if json.Unmarshal(arts[0].Payload, &payload) != nil || payload.ID != "a" || payload.TurnID != "turn" || payload.URL == nil || *payload.URL != "url-loses" {
		t.Fatal(string(arts[0].Payload))
	}
	inputs := []transcript.Artifact{a, a, {Kind: transcript.ArtifactReport, Label: "report"}, {Kind: transcript.ArtifactURL, Label: "link", URL: ptr("")}, {Kind: transcript.ArtifactFile, Label: "file", Path: ptr("file")}, {Kind: transcript.ArtifactImage, Label: "image", Path: ptr("image")}}
	m.RegisterAll(ctx, row, inputs)
	m.RegisterAll(ctx, row, inputs)
	arts, e = svc.Repo().ArtifactsFor(ctx, item.ID)
	if e != nil || len(arts) != 5 {
		t.Fatal(arts, e)
	}
	seen := map[workgraph.ArtifactKind]int{}
	for _, v := range arts {
		seen[v.Kind]++
	}
	if seen[workgraph.ArtifactFile] != 2 || seen[workgraph.ArtifactLink] != 1 || seen[workgraph.ArtifactReport] != 1 {
		t.Fatal(seen)
	}
	audits, e := svc.Repo().EventsFor(ctx, item.ID, 100)
	if e != nil || len(audits) != 6 {
		t.Fatal("existing mirror caused audit amplification", audits, e)
	}
}
func TestSourceAbsentItemAndExternalTriggerAreSilent(t *testing.T) {
	m, _, svc, row, item := fixture(t)
	ctx := context.Background()
	row.ID = "absent"
	a := transcript.Artifact{Kind: transcript.ArtifactFile, Label: "absent"}
	m.Register(ctx, row, a)
	m.RegisterAll(ctx, row, []transcript.Artifact{a})
	if _, e := svc.Record(ctx, workgraph.WorkItemUpsert{WorkspaceID: "w", Kind: workgraph.KindExternalTrigger, SourceID: row.ID, Title: "channel", Status: workgraph.StatusRunning, OwnerKind: workgraph.ActorIntegration, RiskLevel: workgraph.RiskMedium}); e != nil {
		t.Fatal(e)
	}
	m.Register(ctx, row, a)
	v, e := svc.Repo().ArtifactsFor(ctx, item.ID)
	if e != nil || len(v) != 0 {
		t.Fatal(v, e)
	}
	row.ID = "s"
	row.WorkspaceID = "other"
	m.Register(ctx, row, a)
	v, e = svc.Repo().ArtifactsFor(ctx, item.ID)
	if e != nil || len(v) != 0 {
		t.Fatal("workspace leak", v, e)
	}
}
func TestScheduleClonesBeforeLaunchAndCloseJoinsCancelledDatabaseWait(t *testing.T) {
	m, s, svc, row, item := fixture(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	writerDone := make(chan error, 1)
	go func() { writerDone <- s.WithWrite(ctx, func(*sql.Tx) error { close(entered); <-release; return nil }) }()
	<-entered
	path := "original"
	input := []transcript.Artifact{{Kind: transcript.ArtifactFile, Label: "original", Path: &path}}
	if !m.ScheduleAll(row, input) {
		close(release)
		t.Fatal("schedule refused")
	}
	path = "mutated"
	input[0].Label = "mutated"
	input[0].Kind = transcript.ArtifactReport
	close(release)
	if e := <-writerDone; e != nil {
		t.Fatal(e)
	}
	await(t, func() bool { v, _ := svc.Repo().ArtifactsFor(ctx, item.ID); return len(v) == 1 })
	v, e := svc.Repo().ArtifactsFor(ctx, item.ID)
	if e != nil || v[0].Kind != workgraph.ArtifactFile || v[0].Title != "original" || v[0].Reference == nil || *v[0].Reference != "original" {
		t.Fatal(v, e)
	}
	entered, release = make(chan struct{}), make(chan struct{})
	go func() { writerDone <- s.WithWrite(ctx, func(*sql.Tx) error { close(entered); <-release; return nil }) }()
	<-entered
	if !m.ScheduleAll(row, []transcript.Artifact{{Kind: transcript.ArtifactFile, Label: "cancel", Path: ptr("cancel")}}) {
		close(release)
		t.Fatal("schedule refused")
	}
	done := make(chan struct{})
	go func() { m.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("Close failed to cancel/join queued DB work")
	}
	close(release)
	<-writerDone
	if m.ScheduleAll(row, input) {
		t.Fatal("closed mirror accepted work")
	}
	v, e = svc.Repo().ArtifactsFor(ctx, item.ID)
	if e != nil || len(v) != 1 {
		t.Fatal("cancelled mirror touched database", v, e)
	}
}
func TestConcurrentMirrorKeepsArtifactUniquenessWithoutInventingAuditTransaction(t *testing.T) {
	m, _, svc, row, item := fixture(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.Register(context.Background(), row, transcript.Artifact{Kind: transcript.ArtifactFile, Label: "file", Path: ptr("same")})
		}()
	}
	wg.Wait()
	v, e := svc.Repo().ArtifactsFor(context.Background(), item.ID)
	if e != nil || len(v) != 1 {
		t.Fatal(v, e)
	}
}
