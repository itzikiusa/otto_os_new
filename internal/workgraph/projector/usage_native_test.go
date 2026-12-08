//go:build workgraph_native

package projector

import (
	"context"
	"os"
	"otto/internal/productrepo"
	"otto/internal/review"
	"otto/internal/swarmrepo"
	"otto/internal/usage"
	"otto/internal/workflows"
	"otto/internal/workgraph"
	"testing"
	"time"
)

// Root-only actual-engine gate. It uses an explicitly selected existing binary
// and disposable engine/state data. No discovery/downloads or user profiles.
func TestCoordinatorWorkgraphActualUsageCostRefresh(t *testing.T) {
	bin := os.Getenv("OTTO_USAGE_TEST_CLICKHOUSE")
	info, e := os.Stat(bin)
	if bin == "" || e != nil || !info.Mode().IsRegular() {
		t.Fatalf("explicit existing OTTO_USAGE_TEST_CLICKHOUSE required: %v", e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg := usage.DefaultConfig()
	cfg.ClickHousePath = &bin
	engine := usage.StartEngine(ctx, cfg, t.TempDir(), usage.EngineOptions{Locate: func(*string) (string, error) { return bin, nil }})
	defer engine.Close()
	if e = engine.WaitReady(ctx); e != nil {
		t.Fatal(e)
	}
	base, s, _, _ := fixture(t)
	p, e := newProjector(ctx, Options{Store: s, Service: base.service, Events: base.events, Workflows: workflows.NewStore(s), Reviews: review.NewRepository(s), Products: productrepo.New(s), Swarms: swarmrepo.New(s), Usage: engine, ReconcileSeconds: ptr(uint64(0))})
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	makeItem := func(kind workgraph.WorkKind, id string, cost float64) workgraph.WorkItem {
		t.Helper()
		v, e := p.service.Record(ctx, workgraph.WorkItemUpsert{WorkspaceID: "w", Kind: kind, SourceID: id, Title: "private", Status: workgraph.StatusRunning, OwnerKind: workgraph.ActorUser, RiskLevel: workgraph.RiskLow, CostSoFar: &cost})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	session := makeItem(workgraph.KindSession, "private-cost-session", 1)
	external := makeItem(workgraph.KindExternalTrigger, "private-zero-external", 9)
	nonSession := makeItem(workgraph.KindReview, "private-nonsession", 7)
	if e = engine.CommitIngestion(ctx, []byte(`{}`), []usage.Event{{WorkspaceID: "w", SessionID: session.SourceID, Provider: "private", Kind: "completion", CostUSD: 1.25}, {WorkspaceID: "w", SessionID: session.SourceID, Provider: "private", Kind: "completion", CostUSD: 2.25}, {WorkspaceID: "w", SessionID: external.SourceID, Provider: "private", Kind: "completion", CostUSD: 0}, {WorkspaceID: "w", SessionID: nonSession.SourceID, Provider: "private", Kind: "completion", CostUSD: 21}}); e != nil {
		t.Fatal(e)
	}
	if e = engine.FlushIngestion(ctx); e != nil {
		t.Fatal(e)
	}
	check := func(item workgraph.WorkItem, want float64) {
		t.Helper()
		v, e := p.service.Repo().GetItem(ctx, "w", item.ID)
		if e != nil || v.CostSoFar != want {
			t.Fatal(item.Kind, v.CostSoFar, want, e)
		}
	}
	if e = p.RefreshItemCost(ctx, "w", session); e != nil {
		t.Fatal(e)
	}
	check(session, 3.5)
	if e = p.RefreshItemCost(ctx, "w", external); e != nil {
		t.Fatal(e)
	}
	check(external, 9)
	if e = p.RefreshItemCost(ctx, "w", nonSession); e != nil {
		t.Fatal(e)
	}
	check(nonSession, 7)
	if e = p.RefreshSessionCosts(ctx, "w"); e != nil {
		t.Fatal(e)
	}
	check(session, 3.5)
	check(external, 0)
	check(nonSession, 7)
}
