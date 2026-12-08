package projector

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"github.com/mattn/go-sqlite3"
	"net/url"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type trace struct {
	mu  sync.Mutex
	sql []string
}

func (t *trace) record(q string) { t.mu.Lock(); t.sql = append(t.sql, q); t.mu.Unlock() }
func (t *trace) take() []string  { t.mu.Lock(); defer t.mu.Unlock(); v := t.sql; t.sql = nil; return v }

type tracedDriver struct{ trace *trace }

func (d tracedDriver) Open(name string) (driver.Conn, error) {
	c, e := (&sqlite3.SQLiteDriver{}).Open(name)
	if e != nil {
		return nil, e
	}
	return tracedConn{Conn: c, q: c.(driver.QueryerContext), trace: d.trace}, nil
}

type tracedConn struct {
	driver.Conn
	q     driver.QueryerContext
	trace *trace
}

func (c tracedConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.trace.record(q)
	return c.q.QueryContext(ctx, q, args)
}
func fixture(t *testing.T) (*SessionProjector, *state.Store, *sessionsrepo.Repo, *trace) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "project.db")
	store, e := state.Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','x','U',0,'2026-01-01T00:00:00+00:00')")
		if e != nil {
			return e
		}
		_, e = tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','W','/fixture','2026-01-01T00:00:00+00:00')")
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	probe := &trace{}
	name := "workgraph_projection_" + core.NewID()
	sql.Register(name, tracedDriver{probe})
	reader, e := sql.Open(name, (&url.URL{Scheme: "file", Path: path}).String()+"?mode=ro")
	if e != nil {
		t.Fatal(e)
	}
	store.Reader.Close()
	store.Reader = reader
	repo := sessionsrepo.New(store)
	bus, _ := events.NewBus(8)
	t.Cleanup(bus.Close)
	p, e := newSessions(ctx, workgraph.New(workgraph.NewRepo(store), bus), repo, workspaces.New(store), bus, SessionOptions{ReconcileSeconds: ptr(uint64(0))})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(p.Close)
	return p, store, repo, probe
}
func ptr[T any](v T) *T { return &v }
func row(t *testing.T, repo *sessionsrepo.Repo, meta string, kind sessionmodel.Kind, archived bool) sessionmodel.Session {
	t.Helper()
	v, e := repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "w", Kind: kind, Provider: "claude", Title: "session", CWD: "/r", CreatedBy: "u", Meta: json.RawMessage(meta)})
	if e != nil {
		t.Fatal(e)
	}
	if archived {
		if e = repo.SetArchived(context.Background(), v.ID, true); e != nil {
			t.Fatal(e)
		}
	}
	return v
}
func wait(t *testing.T, fn func() bool) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for !fn() {
		if time.Now().After(end) {
			t.Fatal("projector deadline")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func TestSourceSessionClassificationAndCadence(t *testing.T) {
	s := sessionmodel.Session{ID: "s", WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "claude", Title: " ", CWD: "/r", CreatedBy: "u", Status: sessionmodel.Idle, Meta: json.RawMessage(`{}`)}
	up := SessionUpsert(s)
	if up == nil || up.Kind != workgraph.KindSession || up.Title != "claude session" || up.Owner == nil || *up.Owner != "u" || up.Status != workgraph.StatusWaiting || up.ContextSummary == nil || *up.ContextSummary != "claude session · /r" || up.RepoID == nil || *up.RepoID != "/r" {
		t.Fatal(up)
	}
	s.Meta = json.RawMessage(`{"source":"channel","channel":"slack"}`)
	up = SessionUpsert(s)
	if up == nil || up.Kind != workgraph.KindExternalTrigger || up.Owner == nil || *up.Owner != "slack" || up.OwnerKind != workgraph.ActorIntegration {
		t.Fatal(up)
	}
	for _, meta := range []string{`{"source":"review"}`, `{"source":"swarm"}`, `{"source":"goal_loop"}`, `{"source":"product-analysis"}`} {
		s.Meta = json.RawMessage(meta)
		if SessionUpsert(s) != nil {
			t.Fatal(meta)
		}
	}
	s.Meta = json.RawMessage(`{}`)
	s.Archived = true
	if SessionUpsert(s) != nil {
		t.Fatal("archived")
	}
	s.Archived = false
	s.Kind = sessionmodel.Connection
	if SessionUpsert(s) != nil {
		t.Fatal("connection")
	}
	for _, x := range []struct {
		raw  string
		want uint64
	}{{"", 300}, {"0", 0}, {" 17 ", 17}, {"garbage", 300}, {"-1", 300}, {"300", 300}} {
		if got := ParseReconcileSeconds(x.raw); got != x.want {
			t.Fatal(x, got)
		}
	}
	if ReconcileDue(false, 1799*time.Second, 300) || !ReconcileDue(false, 1800*time.Second, 300) || !ReconcileDue(true, 0, 300) || ReconcileDue(false, 16*time.Second, 17) || !ReconcileDue(false, 17*time.Second, 17) {
		t.Fatal("source cadence")
	}
}
func TestSourceSessionReconcileBudgetAndArtifactRepair(t *testing.T) {
	p, store, repo, probe := fixture(t)
	normal := row(t, repo, `{}`, sessionmodel.Agent, false)
	channel := row(t, repo, `{"source":"channel","channel":"slack"}`, sessionmodel.Agent, false)
	row(t, repo, `{"source":"review"}`, sessionmodel.Agent, false)
	row(t, repo, `{}`, sessionmodel.Connection, false)
	for range 60 {
		row(t, repo, `{}`, sessionmodel.Agent, true)
	}
	p.ReconcileSessions(context.Background(), "w")
	items, e := p.service.Repo().ListItems(context.Background(), "w", workgraph.MissionFilter{})
	if e != nil || len(items) != 2 {
		t.Fatal(items, e)
	}
	for _, item := range items {
		a, e := p.service.Repo().ArtifactsFor(context.Background(), item.ID)
		if e != nil || len(a) != 1 || a[0].Reference == nil || (*a[0].Reference != normal.ID && *a[0].Reference != channel.ID) || a[0].WorkItemID == *a[0].Reference {
			t.Fatal(a, e)
		}
	}
	probe.take()
	p.ReconcileSessions(context.Background(), "w")
	queries := probe.take()
	if len(queries) != 2 || !strings.Contains(queries[0], "archived") || !strings.Contains(queries[0], "kind") {
		t.Fatal("unchanged statement budget", queries)
	}
	// Live creates deliberately do not probe/heal an existing deep link.
	var first = items[0]
	if e = store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("DELETE FROM work_artifacts WHERE work_item_id=?", first.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	original, e := repo.Get(context.Background(), first.SourceID)
	if e != nil {
		t.Fatal(e)
	}
	p.handleEvent(context.Background(), events.SessionCreated{Session: original})
	a, e := p.service.Repo().ArtifactsFor(context.Background(), first.ID)
	if e != nil || len(a) != 0 {
		t.Fatal("live path invented missing artifact heal", a, e)
	}
	p.ReconcileSessions(context.Background(), "w")
	a, e = p.service.Repo().ArtifactsFor(context.Background(), first.ID)
	if e != nil || len(a) != 1 {
		t.Fatal("reconcile did not repair", a, e)
	}
}
func TestActualSessionEventsTrailProjectionAndOwnedLoop(t *testing.T) {
	p, store, repo, probe := fixture(t)
	first := row(t, repo, `{}`, sessionmodel.Agent, false)
	p.start()
	ctx := context.Background()
	wait(t, func() bool { item, _ := p.service.Repo().FindSessionItem(ctx, "w", first.ID); return item != nil })
	created := row(t, repo, `{}`, sessionmodel.Agent, false)
	_, _ = p.events.Publish(events.SessionCreated{Session: created})
	var item *workgraph.WorkItem
	wait(t, func() bool { item, _ = p.service.Repo().FindSessionItem(ctx, "w", created.ID); return item != nil })
	_, _ = p.events.Publish(events.SessionStatus{WorkspaceID: "w", SessionID: created.ID, Status: sessionmodel.Idle})
	wait(t, func() bool {
		v, _ := p.service.Repo().GetItem(ctx, "w", item.ID)
		return v.Status == workgraph.StatusWaiting
	})
	activity := activityrepo.New(store)
	trail, e := activity.AppendTrail(ctx, activityrepo.NewTrail{SessionID: created.ID, WorkspaceID: "w", Source: activitymodel.TrailSourceAgent, Kind: activitymodel.TrailKindTool, Level: activitymodel.TrailLevelInfo, Summary: "grep"})
	if e != nil {
		t.Fatal(e)
	}
	_, _ = p.events.Publish(events.TrailAppended{SessionID: created.ID, WorkspaceID: "w", Event: trail})
	wait(t, func() bool {
		audits, _ := p.service.Repo().EventsFor(ctx, item.ID, 100)
		for _, a := range audits {
			if a.EventType == "tool_call" && string(a.Payload) == `{"kind":"tool","summary":"grep"}` && a.Actor == workgraph.ActorAgent {
				return true
			}
		}
		return false
	})
	_, _ = p.events.Publish(events.SessionRemoved{WorkspaceID: "w", SessionID: created.ID})
	wait(t, func() bool {
		v, _ := p.service.Repo().GetItem(ctx, "w", item.ID)
		return v.Status == workgraph.StatusDone
	})
	p.Close()
	probe.take()
	p.ReconcileSessions(ctx, "w")
	if got := probe.take(); len(got) != 0 {
		t.Fatal("closed projector admitted work", got)
	}
}

func TestActualEventRingLagTriggersSessionReconcileBeforeSafetyNet(t *testing.T) {
	p, store, repo, probe := fixture(t)
	ctx := context.Background()
	first := row(t, repo, `{}`, sessionmodel.Agent, false)
	p.seconds = ReconcileDefaultSeconds
	p.period = 20 * time.Millisecond
	p.start()
	var firstItem *workgraph.WorkItem
	wait(t, func() bool {
		firstItem, _ = p.service.Repo().FindSessionItem(ctx, "w", first.ID)
		if firstItem == nil {
			return false
		}
		a, _ := p.service.Repo().ArtifactsFor(ctx, firstItem.ID)
		return len(a) == 1
	})
	missed := row(t, repo, `{}`, sessionmodel.Agent, false)
	if e := repo.UpdateStatus(ctx, first.ID, sessionmodel.Idle); e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	writerDone := make(chan error, 1)
	var releaseOnce sync.Once
	releaseWriter := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseWriter()
	go func() {
		writerDone <- store.WithWrite(ctx, func(*sql.Tx) error { close(entered); <-release; return nil })
	}()
	<-entered
	probe.take()
	_, _ = p.events.Publish(events.SessionStatus{SessionID: first.ID, WorkspaceID: "w", Status: sessionmodel.Idle})
	wait(t, func() bool {
		for _, q := range probe.take() {
			if strings.Contains(q, "kind IN ('session','external_trigger')") {
				return true
			}
		}
		return false
	})
	_, _ = p.events.Publish(events.SessionCreated{Session: missed})
	for range 32 {
		_, _ = p.events.Publish(events.SessionRenamed{SessionID: first.ID, WorkspaceID: "w", Title: "unrelated pressure"})
	}
	releaseWriter()
	if e := <-writerDone; e != nil {
		t.Fatal(e)
	}
	wait(t, func() bool { item, _ := p.service.Repo().FindSessionItem(ctx, "w", missed.ID); return item != nil })
	// Default cadence has a30min safety net; only a real Lagged signal can have
	// caused this short test-period sweep. All reads/writes are real private SQL.
	p.Close()
}
func TestReconcileDueRetainsUnsignedSecondsDomain(t *testing.T) {
	if ReconcileDue(false, 0, ^uint64(0)) {
		t.Fatal("unsigned source cadence wrapped into an immediately due signed duration")
	}
}

func TestWideSourceCadenceCanBeCancelledWithoutDurationWrap(t *testing.T) {
	p, _, _, _ := fixture(t)
	p.seconds = ^uint64(0)
	p.period = boundedPeriod(p.seconds)
	if p.period != 0 {
		t.Fatal("wide seconds narrowed")
	}
	p.start()
	done := make(chan struct{})
	go func() { p.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wide wait outlived owner")
	}
}
