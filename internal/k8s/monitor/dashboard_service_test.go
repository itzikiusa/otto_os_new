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
	"testing"
)

func TestSourceDashboardHealthBadgeAndScopedStatusRedaction(t *testing.T) {
	st := k8s.EmptyMonitorStatus("c")
	pods := map[string]any{"failed": json.Number("0"), "crashloop": json.Number("0")}
	if HealthBadge(false, &st, nil, pods) != "off" || HealthBadge(true, nil, nil, pods) != "unknown" {
		t.Fatal("off/unknown")
	}
	st.LastError = "private ns"
	if HealthBadge(true, &st, nil, pods) != "degraded" {
		t.Fatal("error")
	}
	now := "2026-01-01T00:00:00Z"
	st.LastOKAt = &now
	if HealthBadge(true, &st, nil, pods) != "healthy" {
		t.Fatal("healthy")
	}
	pods["crashloop"] = json.Number("1")
	if HealthBadge(true, &st, nil, pods) != "incident" {
		t.Fatal("incident")
	}
	st.PodsSeen = 10
	st.PodsScraped = 8
	st.PodsFailed = 2
	st.MetricsServer = "forbidden: private namespace"
	v := HealthDigest{"workloads": []any{map[string]any{"namespace": "shop"}, map[string]any{"namespace": "private"}}, "namespaces": []string{"private", "shop"}, "status": jsonObject(st)}
	out := ScopeWorkloads(v, NSScope{Kind: NSOnly, Namespaces: []string{"shop"}})
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "private") || !strings.Contains(string(b), `"restricted":true`) || !strings.Contains(string(b), `"pods_seen":0`) || !strings.Contains(string(b), `"metrics_server":"forbidden"`) {
		t.Fatal(string(b))
	}
	b, _ = json.Marshal(v)
	if !strings.Contains(string(b), "private") {
		t.Fatal("caller/cache owned value mutated")
	}
}
func TestSourceDashboardOfflineConfigAndHealth(t *testing.T) {
	collector, _, _, _, _ := cycleFixture(t)
	ctx := context.Background()
	u, e := identity.New(collector.store).Create(ctx, "dashboard-root", "hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	ns := "shop"
	if _, e = k8s.NewClustersRepo(collector.store).Create(ctx, k8s.NewCluster{ID: "c1", Name: "Cluster", Source: k8s.Kubeconfig, ContextName: "ctx", DefaultNamespace: &ns}); e != nil {
		t.Fatal(e)
	}
	s, e := NewDashboardService(DashboardOptions{Store: collector.store, Factory: collector.factory, Cache: collector.cache, Latest: collector.latest})
	if e != nil {
		t.Fatal(e)
	}
	got, e := s.GetConfig(ctx, u, "c1")
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), `"presets":[`) || !strings.Contains(string(b), `"status":null`) {
		t.Fatal(string(b))
	}
	cfg := DefaultConfig()
	saved, e := s.PutConfig(ctx, u, "c1", cfg)
	if e != nil {
		t.Fatal(e)
	}
	b, _ = json.Marshal(saved)
	if !strings.Contains(string(b), `"enabled":false`) {
		t.Fatal(string(b))
	}
	cfg.Enabled = true
	_, e = s.PutConfig(ctx, u, "c1", cfg)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatal(e)
	}
	got, e = s.Health(ctx, u, "c1", WindowQuery{})
	if e != nil {
		t.Fatal(e)
	}
	b, _ = json.Marshal(got)
	if !strings.Contains(string(b), "usage engine (ClickHouse) is not available") {
		t.Fatal(string(b))
	}
	if _, e = s.Workloads(ctx, u, "c1", WindowQuery{}); e == nil {
		t.Fatal("workloads fake offline success")
	}
	if _, e = s.Series(ctx, u, "c1", DashboardSeriesQuery{Metric: "cpu"}); e == nil {
		t.Fatal("series fake offline success")
	}
	if _, e = s.Events(ctx, u, "c1", DashboardEventsQuery{}); e == nil {
		t.Fatal("events fake offline success")
	}
	if _, e = s.RunNow(ctx, u, "c1"); e == nil {
		t.Fatal("run fake offline success")
	}
	if _, e = s.TestProbes(ctx, u, "c1", TestRequest{}); e == nil || !strings.Contains(e.Error(), "no probes configured") {
		t.Fatal(e)
	}
	overview, e := s.Overview(ctx, u, WindowQuery{})
	if e != nil || len(overview) != 1 {
		t.Fatal(overview, e)
	}
	b, _ = json.Marshal(overview)
	if !strings.Contains(string(b), `"health":"off"`) || strings.Contains(string(b), "private") {
		t.Fatal(string(b))
	}
}

func TestDashboardLiveSinkScopeCacheAndNamespaceSparkIsolation(t *testing.T) {
	collector, _, _, _, _ := cycleFixture(t)
	ctx := context.Background()
	store := collector.store
	root, e := identity.New(store).Create(ctx, "dashboard-live-root", "hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(store).Create(ctx, "dashboard-scoped", "hash", "Scoped", false)
	if e != nil {
		t.Fatal(e)
	}
	ns := "shop"
	if _, e = k8s.NewClustersRepo(store).Create(ctx, k8s.NewCluster{ID: "c1", Name: "Cluster", Source: k8s.Kubeconfig, ContextName: "ctx", DefaultNamespace: &ns}); e != nil {
		t.Fatal(e)
	}
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Namespaces = []string{"shop", "private"}
	if _, e = k8s.NewMonitorRepo(store).UpsertConfig(ctx, ToRow("c1", cfg)); e != nil {
		t.Fatal(e)
	}
	stamp := "2026-01-01T00:00:00Z"
	status := k8s.EmptyMonitorStatus("c1")
	status.LastCycleAt = &stamp
	status.LastOKAt = &stamp
	status.PodsSeen = 2
	status.PodsScraped = 1
	status.PodsFailed = 1
	status.LastError = "private pod failed"
	status.MetricsServer = "forbidden: private namespace"
	snap := Snapshot{}
	for _, namespace := range []string{"shop", "private"} {
		p := DefaultPodSnap()
		p.Name = "web-1"
		p.Namespace = namespace
		p.Workload = "web"
		p.WorkloadKind = "deployments"
		p.Phase = "Running"
		snap[SnapKey(namespace, p.Name)] = p
	}
	raw, _ := json.Marshal(snap)
	status.Snapshot = raw
	if e = k8s.NewMonitorRepo(store).UpsertStatus(ctx, status); e != nil {
		t.Fatal(e)
	}
	peer := &fleetPeer{available: true, query: func(sql string) ([]any, error) {
		if strings.Contains(sql, "AS rps") && strings.Contains(sql, "AS mem") {
			return []any{map[string]any{"namespace": "shop", "workload": "web", "mem": json.Number("1"), "rps": json.Number("2")}, map[string]any{"namespace": "private", "workload": "web", "mem": json.Number("100"), "rps": json.Number("200")}}, nil
		}
		if strings.Contains(sql, "AS ts, namespace") {
			return []any{map[string]any{"namespace": "shop", "detail": "{\"bad\":\"\\ud800\"}"}}, nil
		}
		if strings.Contains(sql, " AS v") {
			return []any{map[string]any{"t": "bucket", "v": "1e999"}}, nil
		}
		return []any{}, nil
	}}
	opts := collector.options
	opts.Sink = peer
	c, e := NewCollector(opts)
	if e != nil {
		t.Fatal(e)
	}
	service, e := NewDashboardService(DashboardOptions{Store: store, Factory: collector.factory, Sink: peer, Collector: c, Cache: collector.cache, Latest: collector.latest, Now: collector.options.Now})
	if e != nil {
		t.Fatal(e)
	}
	full, e := service.Workloads(ctx, root, "c1", WindowQuery{})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(full)
	if !strings.Contains(string(b), "private") || !strings.Contains(string(b), `"mem":[1.0]`) || !strings.Contains(string(b), `"mem":[100.0]`) {
		t.Fatal(string(b))
	}
	queries := peer.count()
	if e = access.NewGrantsRepo(store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(store)
	policy, e := repo.GetPolicy(ctx, access.K8sCluster, "c1")
	if e != nil {
		t.Fatal(e)
	}
	policy.Mode = access.Enforced
	children := []string{"namespace:shop"}
	policy.Rules = []access.AccessRule{{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover", "metrics"}, Children: &children}}
	if _, e = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: root.ID}); e != nil {
		t.Fatal(e)
	}
	scoped, e := service.Workloads(ctx, user, "c1", WindowQuery{})
	if e != nil {
		t.Fatal(e)
	}
	b, _ = json.Marshal(scoped)
	if strings.Contains(string(b), "private") || !strings.Contains(string(b), `"restricted":true`) || !strings.Contains(string(b), `"pods_seen":0`) || peer.count() != queries {
		t.Fatal(string(b), peer.count(), queries)
	}
	overview, e := service.Overview(ctx, user, WindowQuery{})
	if e != nil || len(overview) != 1 {
		t.Fatal(overview, e)
	}
	b, _ = json.Marshal(overview)
	if strings.Contains(string(b), "private") || !strings.Contains(string(b), `"restricted":true`) || !strings.Contains(string(b), `"status":null`) {
		t.Fatal(string(b))
	}
	if _, e = service.Health(ctx, user, "c1", WindowQuery{}); e == nil || !strings.Contains(e.Error(), "whole cluster") {
		t.Fatal(e)
	}
	points, e := service.Series(ctx, user, "c1", DashboardSeriesQuery{Metric: "requests_total"})
	if e != nil {
		t.Fatal(e)
	}
	b, _ = json.Marshal(points)
	if !strings.Contains(string(b), `"kind":"rate"`) || !strings.Contains(string(b), `"v":null`) {
		t.Fatal(string(b))
	}
	peer.mu.Lock()
	last := peer.queries[len(peer.queries)-1]
	peer.mu.Unlock()
	if !strings.Contains(last, "namespace IN ('shop')") {
		t.Fatal(last)
	}
	events, e := service.Events(ctx, user, "c1", DashboardEventsQuery{})
	if e != nil {
		t.Fatal(e)
	}
	b, _ = json.Marshal(events)
	if len(events) != 1 || !strings.Contains(string(b), `"detail":null`) {
		t.Fatal(string(b))
	}
}

type dashboardWireSink struct {
	*cycleSink
	ddl *schemaPeer
}

func (s *dashboardWireSink) Exec(ctx context.Context, sql string) error { return s.ddl.Exec(ctx, sql) }
func (s *dashboardWireSink) QueryRows(ctx context.Context, sql string) ([]any, error) {
	if strings.Contains(sql, "system.") {
		return s.ddl.QueryRows(ctx, sql)
	}
	return s.cycleSink.QueryRows(ctx, sql)
}
func TestDashboardTestAndRunNowUsePrivateCLIAndPersistActualOutcome(t *testing.T) {
	collector, sink, cluster, cfg, env := cycleFixture(t)
	ctx := context.Background()
	root, e := identity.New(collector.store).Create(ctx, "inline-root", "hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	ns := "shop"
	if _, e = k8s.NewClustersRepo(collector.store).Create(ctx, k8s.NewCluster{ID: cluster.ID, Name: cluster.Name, Source: k8s.Imported, ContextName: "private", DefaultNamespace: &ns}); e != nil {
		t.Fatal(e)
	}
	if _, e = k8s.NewMonitorRepo(collector.store).UpsertConfig(ctx, ToRow(cluster.ID, cfg)); e != nil {
		t.Fatal(e)
	}
	wire := &dashboardWireSink{cycleSink: sink, ddl: &schemaPeer{tables: map[string]bool{}, stats: map[string]map[string]any{}}}
	options := collector.options
	options.Sink = wire
	collector, e = NewCollector(options)
	if e != nil {
		t.Fatal(e)
	}
	service, e := NewDashboardService(DashboardOptions{Store: collector.store, Factory: collector.factory, Sink: wire, Collector: collector, Cache: collector.cache, Latest: collector.latest, ForwardOptions: k8s.ForwardOptions{Environment: *env}, Now: collector.options.Now})
	if e != nil {
		t.Fatal(e)
	}
	result, e := service.TestProbes(ctx, root, cluster.ID, TestRequest{})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(result)
	if e != nil || !strings.Contains(string(raw), `"namespace":"shop"`) || !strings.Contains(string(raw), `"probes":[`) || !strings.Contains(string(raw), `"name":"info"`) {
		t.Fatal(string(raw), e)
	}
	status, e := service.RunNow(ctx, root, cluster.ID)
	if e != nil || status.LastCycleAt == nil || status.PodsSeen == 0 {
		t.Fatal(status, e)
	}
	saved, e := k8s.NewMonitorRepo(collector.store).GetStatus(ctx, cluster.ID)
	if e != nil || saved == nil || saved.LastCycleAt == nil || *saved.LastCycleAt != *status.LastCycleAt || len(saved.Snapshot) == 0 {
		t.Fatal(saved, e)
	}
	if collector.latest.Get(cluster.ID, status.LastCycleAt) == nil {
		t.Fatal("run-now snapshot not published")
	}
	sink.mu.Lock()
	samples := len(sink.rows["k8s_samples"])
	sink.mu.Unlock()
	if samples == 0 {
		t.Fatal("run-now never inserted real cycle fixture rows")
	}
}

func TestSourceHealthBadgeUsesJSONU64NotFloatOrStringCoercion(t *testing.T) {
	status := k8s.EmptyMonitorStatus("c")
	stamp := "2026-01-01T00:00:00Z"
	status.LastOKAt = &stamp
	for _, bad := range []any{"1", float64(1), json.Number("1.0"), json.Number("18446744073709551616")} {
		if got := HealthBadge(true, &status, nil, map[string]any{"failed": bad}); got != "healthy" {
			t.Fatalf("JSON non-u64 %T(%v) produced %s", bad, bad, got)
		}
	}
	for _, good := range []any{uint64(1), json.Number("1"), int(1)} {
		if got := HealthBadge(true, &status, nil, map[string]any{"failed": good}); got != "incident" {
			t.Fatalf("u64 %T(%v) produced %s", good, good, got)
		}
	}
}
