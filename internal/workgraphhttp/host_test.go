package workgraphhttp

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/review"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/swarmrepo"
	"otto/internal/usage"
	"otto/internal/workflows"
	"otto/internal/workgraph"
	"otto/internal/workgraph/projector"
	"testing"
)

func TestHTTPWholeProjectorUsesActualParentsAndOfflineUsageWithoutFakeTotals(t *testing.T) {
	f := fixture(t)
	ctx := context.Background()
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	f.svc = workgraph.New(workgraph.NewRepo(f.store), bus)
	engine := usage.StartEngine(ctx, usage.Config{Enabled: false}, t.TempDir(), usage.EngineOptions{Locate: func(*string) (string, error) { return "", errors.New("private usage unavailable") }})
	t.Cleanup(func() { engine.Close() })
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.ws, Kind: sessionmodel.Agent, Provider: "claude", Title: "private actual session", CWD: t.TempDir(), CreatedBy: f.user.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	zero := uint64(0)
	host, e := projector.New(ctx, projector.Options{Store: f.store, Service: f.svc, Events: bus, Workflows: workflows.NewStore(f.store), Reviews: review.NewRepository(f.store), Products: productrepo.New(f.store), Swarms: swarmrepo.New(f.store), Usage: engine, ReconcileSeconds: &zero})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(host.Close)
	original := f.handler.(*handler).o
	original.Service = f.svc
	original.Host = host
	f.handler, e = New(original)
	if e != nil {
		t.Fatal(e)
	}
	response := f.call(t, "POST", "/backfill", "", "user")
	expect(t, response, 200)
	item, e := f.svc.Repo().FindBySource(ctx, f.ws, workgraph.KindSession, row.ID)
	if e != nil || item == nil {
		t.Fatal("actual source session not projected", item, e)
	}
	if e = f.svc.SetCost(ctx, f.ws, item.ID, 3.5); e != nil {
		t.Fatal(e)
	}
	response = f.call(t, "GET", "/items/"+item.ID, "", "user")
	expect(t, response, 200)
	var detail workgraph.WorkItemDetail
	if e = json.Unmarshal(response.Body.Bytes(), &detail); e != nil || detail.CostSoFar != 3.5 || detail.SourceID != row.ID {
		t.Fatal("offline usage manufactured cost", detail, e)
	}
	response = f.call(t, "POST", "/backfill", "", "user")
	expect(t, response, 200)
	updated, e := f.svc.Repo().GetItem(ctx, f.ws, item.ID)
	if e != nil || updated.CostSoFar != 3.5 {
		t.Fatal(updated, e)
	}
	host.Close()
	expect(t, f.call(t, "POST", "/backfill", "", "user"), 409)
	if e = f.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("host closed borrowed store", e)
	}
}
