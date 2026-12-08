package dbviewer

import (
	"context"
	"otto/internal/core"
	"otto/internal/dbdrivers/completion"
	"otto/internal/dbdrivers/model"
	"sync"
	"testing"
	"time"
)

type completionBoundaryFixture struct {
	*resolutionDriver
	started, release, finished chan struct{}
	once                       sync.Once
	mu2                        sync.Mutex
	calls, invalidated         int
}

func (d *completionBoundaryFixture) Completion(ctx context.Context, _ model.Config, _ model.CompletionContext) (model.CompletionResponse, error) {
	d.mu2.Lock()
	d.calls++
	d.mu2.Unlock()
	d.once.Do(func() { close(d.started) })
	select {
	case <-d.release:
	case <-ctx.Done():
		return model.CompletionResponse{}, ctx.Err()
	}
	close(d.finished)
	return model.CompletionResponse{Items: []model.CompletionItem{{Label: "GET", Kind: model.CompletionCommand}, {Label: "SET", Kind: model.CompletionCommand}}}, nil
}
func (d *completionBoundaryFixture) InvalidateCompletionCache(context.Context, model.Config) {
	d.mu2.Lock()
	d.invalidated++
	d.mu2.Unlock()
}
func TestCompletionLegacyDetachedWorkSurvivesSupersededRequest(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	driver := &completionBoundaryFixture{resolutionDriver: base, started: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	s.registry.drivers[model.Redis] = driver
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := s.Completion(ctx, c.ID, "alice", model.CompletionContext{Prefix: "GE"}); done <- e }()
	select {
	case <-driver.started:
	case <-time.After(time.Second):
		t.Fatal("completion not started")
	}
	cancel()
	select {
	case e := <-done:
		if e != context.Canceled {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("superseded request still waiting")
	}
	close(driver.release)
	select {
	case <-driver.finished:
	case <-time.After(time.Second):
		t.Fatal("build was canceled")
	}
	mustOK(t, s.RefreshCompletionCache(context.Background(), c.ID, "alice"))
	driver.mu2.Lock()
	defer driver.mu2.Unlock()
	if driver.calls != 1 || driver.invalidated != 1 {
		t.Fatal(driver.calls, driver.invalidated)
	}
}
func TestCompletionActualRedisNativeCatalogAndSecretReadCache(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	for range 2 {
		result := mustValue(s.Completion(context.Background(), id, "alice", model.CompletionContext{Prefix: "GE"}))
		found := false
		for _, item := range result.Items {
			if !completion.FuzzyContains(item.Label, "ge") {
				t.Fatal("unmatched item", item)
			}
			found = found || item.Label == "GET"
		}
		if !found {
			t.Fatal("missing native GET", result)
		}
	}
	backend := s.secrets.store.(*secretFixture)
	if backend.reads != 1 {
		t.Fatal("per-keystroke credential read", backend.reads)
	}
	mustOK(t, s.RefreshCompletionCache(context.Background(), id, "alice"))
	if backend.reads != 2 {
		t.Fatal("refresh must use fresh secret", backend.reads)
	}
}
func TestEnforcedCompletionRequiresSelectedAuthorizedDatabase(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	_ = storePolicy(t, s.pool, policyFor(id, "bob", []string{"discover", "db_browse"}, nil))
	_, e := s.Completion(context.Background(), id, "bob", model.CompletionContext{Prefix: "GE"})
	assertErrorKind(t, e, core.Forbidden, "select an authorized database")
}

// This fixture verifies service graph/cache/assembly composition, not a native
// PostgreSQL server. Native engine protocol proofs remain engine-owned.
type enforcedCompletionBoundary struct {
	*graphFixtureDriver
	assembled   *model.SchemaSnapshot
	invalidated int
}

func (d *enforcedCompletionBoundary) AssembleCompletion(snapshot *model.SchemaSnapshot, _ model.CompletionContext) []model.CompletionItem {
	d.assembled = snapshot
	return []model.CompletionItem{{Label: snapshot.Objects[0].Name, Kind: model.CompletionTable}, {Label: "unmatched", Kind: model.CompletionKeyword}}
}
func (d *enforcedCompletionBoundary) InvalidateCompletionCache(context.Context, model.Config) {
	d.invalidated++
}
func TestEnforcedCompletionCachesPerUserSchemaAndRefreshesGraph(t *testing.T) {
	s, id, base := graphFixture(t)
	base.bulk = &model.SchemaGraph{Schema: "app", Tables: []model.GraphTable{{Name: "people", Columns: []model.GraphColumn{{Name: "id", PrimaryKey: true}}}}, Edges: []model.GraphEdge{}}
	driver := &enforcedCompletionBoundary{graphFixtureDriver: base}
	s.registry.drivers[model.Postgres] = driver
	children := []string{"app"}
	_ = storePolicy(t, s.pool, policyFor(id, "bob", []string{"discover", "db_browse"}, &children))
	request := model.CompletionContext{Database: testPtr("app"), Prefix: "SELECT * FROM pe"}
	for range 2 {
		result := mustValue(s.Completion(context.Background(), id, "bob", request))
		if len(result.Items) != 1 || result.Items[0].Label != "people" {
			t.Fatal(result)
		}
	}
	if base.bulkCalls.Load() != 1 || driver.assembled.Objects[0].Fields[0].Rank != model.RankPK {
		t.Fatal("snapshot composition", base.bulkCalls.Load(), driver.assembled)
	}
	// Refresh uses discover, then drops ready graph and service snapshot entries.
	mustOK(t, s.RefreshCompletionCache(context.Background(), id, "bob"))
	_ = mustValue(s.Completion(context.Background(), id, "bob", request))
	if base.bulkCalls.Load() != 2 || driver.invalidated != 1 {
		t.Fatal("refresh did not re-introspect", base.bulkCalls.Load(), driver.invalidated)
	}
	_, e := s.pool.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='bob'`)
	mustOK(t, e)
	_, e = s.Completion(context.Background(), id, "bob", request)
	assertErrorKind(t, e, core.Forbidden, "account disabled")
}
