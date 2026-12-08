package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"strings"
	"sync"
	"testing"
	"time"
)

type fleetPeer struct {
	mu        sync.Mutex
	queries   []string
	available bool
	query     func(string) ([]any, error)
}

func (p *fleetPeer) Available() bool { return p.available }
func (p *fleetPeer) Exec(context.Context, string) error {
	return errors.New("fleet must never execute writes")
}
func (p *fleetPeer) InsertNDJSON(context.Context, string, string) error {
	return errors.New("fleet must never insert")
}
func (p *fleetPeer) QueryRows(ctx context.Context, q string) ([]any, error) {
	p.mu.Lock()
	p.queries = append(p.queries, q)
	fn := p.query
	p.mu.Unlock()
	return fn(q)
}
func (p *fleetPeer) count() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.queries) }
func fleetServiceFixture(t *testing.T) (*FleetService, *fleetPeer, identity.User, identity.User) {
	t.Helper()
	collector, _, _, _, _ := cycleFixture(t)
	ctx := context.Background()
	root, e := identity.New(collector.store).Create(ctx, "fleet-root", "hash", "Fleet Root", true)
	if e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(collector.store).Create(ctx, "fleet-view", "hash", "Fleet Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []k8s.NewCluster{{ID: "c1", Name: "οσ", Source: k8s.Imported, ContextName: "ctx"}, {ID: "c2", Name: "ΟΣ", Source: k8s.Imported, ContextName: "ctx"}} {
		if _, e = k8s.NewClustersRepo(collector.store).Create(ctx, c); e != nil {
			t.Fatal(e)
		}
	}
	if e = access.NewGrantsRepo(collector.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	resources := access.NewResourceAccessRepo(collector.store)
	for _, id := range []string{"c1", "c2"} {
		policy, e := resources.GetLivePolicy(ctx, access.K8sCluster, id)
		if e != nil {
			t.Fatal(e)
		}
		policy.Mode = access.Enforced
		policy.Rules = []access.AccessRule{}
		if id == "c1" {
			namespaces := []string{"namespace:shop"}
			policy.Rules = []access.AccessRule{{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover", "metrics"}, Children: &namespaces}}
		}
		if _, e = resources.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: root.ID}); e != nil {
			t.Fatal(e)
		}
	}
	peer := &fleetPeer{available: true, query: func(string) ([]any, error) { return []any{}, nil }}
	// Keep the rate fixture on one deterministic hourly observation span.
	// A one-second phase yields 86401 seconds without changing source arithmetic.
	now := time.Unix(classifyNow(t).Unix()+1, 0).UTC()
	service, e := NewFleetService(FleetOptions{Store: collector.store, Sink: peer, Cache: NewDashboardCache(), Now: func() time.Time { return now }})
	if e != nil {
		t.Fatal(e)
	}
	return service, peer, root, user
}
func TestSourceMonitorFleetFilterCacheScopeAndRegistryFingerprint(t *testing.T) {
	service, peer, root, user := fleetServiceFixture(t)
	peer.query = func(q string) ([]any, error) {
		return []any{map[string]any{"cluster_id": "c1", "namespace": "shop", "workload": "web", "n": "12"}, map[string]any{"cluster_id": "c2", "namespace": "payments", "workload": "secret", "n": "99"}}, nil
	}
	all, e := service.Filters(context.Background(), root, FleetQuery{})
	if e != nil || len(all["clusters"].([]any)) != 2 {
		t.Fatal(all, e)
	}
	forged := FleetScope{{Cluster: "c2"}}
	limited, e := service.Filters(context.Background(), user, FleetQuery{Scope: &forged})
	if e != nil || len(limited["clusters"].([]any)) != 1 || len(limited["namespaces"].([]any)) != 1 || limited["clusters"].([]any)[0].(map[string]any)["id"] != "c1" {
		t.Fatal(limited, e)
	}
	if peer.count() != 2 {
		t.Fatal("scope cache collision", peer.count())
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := service.Filters(context.Background(), user, FleetQuery{}); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if peer.count() != 2 {
		t.Fatal("identical scoped cache not shared", peer.count())
	}
	if _, e = service.store.Writer.ExecContext(context.Background(), "UPDATE k8s_clusters SET name=? WHERE id=?", "changed", "c1"); e != nil {
		t.Fatal(e)
	}
	fresh, e := service.Filters(context.Background(), user, FleetQuery{})
	if e != nil || fresh["clusters"].([]any)[0].(map[string]any)["name"] != "changed" || peer.count() != 3 {
		t.Fatal(fresh, e, peer.count())
	}
	open := FleetQuery{}.cacheIdentity()
	restricted := FleetQuery{Scope: &forged}.cacheIdentity()
	if open == restricted {
		t.Fatal("scope omitted from cache identity")
	}
}
func TestSourceMonitorFleetTableWideRowsFallbackAndSourceUnicodeSort(t *testing.T) {
	service, peer, root, _ := fleetServiceFixture(t)
	peer.query = func(q string) ([]any, error) {
		if strings.Contains(q, "FROM k8s_events") {
			return []any{map[string]any{"cluster_id": "c1", "namespace": "shop", "workload": "web", "kind": "restart", "class": "oom", "n": "2"}, map[string]any{"cluster_id": "gone", "namespace": "old", "workload": "orphan", "kind": "churn", "class": "planned", "n": "1"}}, nil
		}
		return []any{map[string]any{"cluster_id": "c1", "namespace": "shop", "workload": "web", "n": "2", "pods": "3", "mem_n": "4", "mem_sum": "20", "mem_max": "9", "last_mem_ts": "100", "last_mem": "8", "req": "60", "err": "6", "lat_sum": "0.4", "lat_cnt": "2"}}, nil
	}
	out, e := service.Table(context.Background(), root, FleetQuery{})
	if e != nil {
		t.Fatal(e)
	}
	rows := out["rows"].([]any)
	if len(rows) != 2 || out["total"] != 2 || rows[0].(map[string]any)["mem_avg"] != float64(10) || rows[0].(map[string]any)["pods"] != uint64(3) || rows[0].(map[string]any)["err_pct"] != float64(10) {
		t.Fatal(out)
	}
	gone := rows[1].(map[string]any)
	if gone["cluster"].(map[string]any)["name"] != "gone" || gone["cluster"].(map[string]any)["environment"] != "dev" || gone["pods"] != uint64(0) {
		t.Fatal(gone)
	}
	peer.query = func(q string) ([]any, error) {
		if strings.Contains(q, "FROM k8s_events") {
			return []any{}, nil
		}
		return []any{map[string]any{"cluster_id": "c1", "namespace": "n", "workload": "w", "n": "1"}, map[string]any{"cluster_id": "c2", "namespace": "n", "workload": "w", "n": "1"}}, nil
	}
	sorted, e := service.Table(context.Background(), root, FleetQuery{Sort: ptr("cluster"), Dir: ptr("asc")})
	if e != nil || sorted["rows"].([]any)[0].(map[string]any)["cluster_id"] != "c2" {
		t.Fatal(sorted, e)
	}
	if _, e = service.Table(context.Background(), root, FleetQuery{Sort: ptr("drop;")}); errorKindOf(e) != core.Invalid {
		t.Fatal(e)
	}
}
func TestSourceMonitorFleetSeriesBatchUsesSingleRouteCache(t *testing.T) {
	service, peer, root, _ := fleetServiceFixture(t)
	peer.query = func(q string) ([]any, error) { return []any{map[string]any{"g": "c1/shop", "t": "at", "v": "3"}}, nil }
	out, e := service.SeriesBatch(context.Background(), root, FleetQuery{Metrics: ptr(" mem, rps, mem "), By: ptr("namespace")})
	if e != nil || len(out["series"].(map[string]any)) != 2 || peer.count() != 2 {
		t.Fatal(out, e, peer.count())
	}
	one, e := service.Series(context.Background(), root, FleetQuery{Metric: ptr("mem"), By: ptr("namespace")})
	if e != nil || peer.count() != 2 || one["unit"] != "bytes" || one["series"].([]any)[0].(map[string]any)["label"] != "οσ/shop" {
		t.Fatal(one, e, peer.count())
	}
	if _, e = service.SeriesBatch(context.Background(), root, FleetQuery{Metrics: ptr("")}); errorKindOf(e) != core.Invalid {
		t.Fatal(e)
	}
	restarts, e := service.Series(context.Background(), root, FleetQuery{})
	if e != nil || restarts["by"] != "class" {
		t.Fatal(restarts, e)
	}
}
func TestSourceMonitorFleetEventsDecodeAndRequestsMetadataOutsideCache(t *testing.T) {
	service, peer, root, _ := fleetServiceFixture(t)
	peer.query = func(q string) ([]any, error) {
		if strings.HasPrefix(q, "SELECT count()") {
			return []any{map[string]any{"n": "1"}}, nil
		}
		if strings.Contains(q, "FROM k8s_events") {
			return []any{map[string]any{"cluster_id": "gone", "detail": `{"unused":"\ud800"}`}}, nil
		}
		return []any{map[string]any{"path": "/x", "method": "GET", "rps": "10", "err_rps": "2", "avg_ms": "12"}, map[string]any{"path": "", "rps": "100"}}, nil
	}
	event, e := service.Events(context.Background(), root, FleetQuery{})
	if e != nil || event["total"] != uint64(1) || event["rows"].([]any)[0].(map[string]any)["detail"] != nil {
		t.Fatal(event, e)
	}
	first, e := service.Requests(context.Background(), root, FleetQuery{})
	if e != nil || len(first["rows"].([]any)) != 1 || first["rows"].([]any)[0].(map[string]any)["err_pct"] != float64(20) || len(first["disabled_on"].([]any)) != 2 {
		t.Fatal(first, e)
	}
	before := peer.count()
	cfg := DefaultConfig()
	cfg.RequestLabels = true
	if _, e = k8s.NewMonitorRepo(service.store).UpsertConfig(context.Background(), ToRow("c1", cfg)); e != nil {
		t.Fatal(e)
	}
	second, e := service.Requests(context.Background(), root, FleetQuery{})
	if e != nil || len(second["enabled_on"].([]any)) != 1 || len(second["disabled_on"].([]any)) != 1 || peer.count() != before {
		t.Fatal(second, e, peer.count())
	}
	raw, e := json.Marshal(second)
	if e != nil || !strings.Contains(string(raw), `"err_pct":20.0`) {
		t.Fatal(string(raw), e)
	}
}
func TestSourceMonitorFleetOfflineDoesNotInventRows(t *testing.T) {
	service, peer, root, _ := fleetServiceFixture(t)
	peer.available = false
	if _, e := service.Filters(context.Background(), root, FleetQuery{}); errorKindOf(e) != core.Conflict {
		t.Fatal(e)
	}
	if peer.count() != 0 {
		t.Fatal("offline query ran")
	}
}
