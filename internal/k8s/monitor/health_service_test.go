package monitor

import (
	"context"
	"errors"
	"math"
	"otto/internal/chronotime"
	"otto/internal/k8s"
	"strings"
	"sync"
	"testing"
	"time"
)

func healthFixture(t *testing.T) (*HealthService, Snapshot, *map[string][]any) {
	t.Helper()
	now := classifyNow(t)
	unix := now.Unix()
	window := int64(3600)
	filter := " AND cluster_id = 'c1'"
	rows := map[string][]any{}
	fill := func(parts []WSpan, row map[string]any) {
		for _, p := range parts {
			rows[WideTotalsIn(p, WorkloadLevel, WorkloadLevel, filter)] = []any{row}
		}
	}
	fill(PlanTotal(unix, window, 0), map[string]any{"cluster_id": "c1", "namespace": "ns", "workload": "api", "n": "1", "req": "120", "err": "3", "hist": map[string]any{"0.1": "95", "+Inf": "100"}})
	fill(PlanTotal(unix, window+86400, window), map[string]any{"cluster_id": "c1", "namespace": "ns", "workload": "api", "req": "8640", "err": "0", "lat_sum": "30", "lat_cnt": "100"})
	fill(PlanTotal(unix, window+900, window-900), map[string]any{"cluster_id": "c1", "namespace": "ns", "workload": "api", "mem_n": "2", "mem_sum": "100"})
	rows[LatestMemorySQL([]string{"c1"}, nil, 900)] = []any{map[string]any{"namespace": "ns", "workload": "api", "pod": "a", "mem": "80"}, map[string]any{"namespace": "ns", "workload": "api", "pod": "b", "mem": "100"}, map[string]any{"namespace": "ns", "workload": "api", "pod": "gone", "mem": "5"}}
	rows[RestartCountsSQL([]string{"c1"}, nil, time.Hour)] = []any{map[string]any{"namespace": "ns", "workload": "api", "pod": "a", "kind": "restart", "class": "oom", "n": "2"}, map[string]any{"namespace": "ns", "workload": "api", "pod": "gone", "kind": "restart", "class": "crash", "n": "3"}, map[string]any{"namespace": "ns", "workload": "api", "kind": "churn", "class": "completed", "n": "1"}, map[string]any{"namespace": "ns", "workload": "api", "kind": "churn", "class": "unknown", "n": "2"}, map[string]any{"namespace": "other", "workload": "api", "pod": "a", "kind": "restart", "class": "probe", "n": "4"}}
	p := DefaultPodSnap()
	p.Namespace = "ns"
	p.Workload = "api"
	p.Name = "a"
	p.Phase = "Running"
	p.Ready = true
	p.MemLimit = 100
	p.Version = "1"
	p.WorkloadKind = "deployment"
	b := p
	b.Name = "b"
	b.Version = "2"
	other := p
	other.Namespace = "other"
	var mu sync.Mutex
	peer := totalsPeer{func(ctx context.Context, q string) ([]any, error) {
		mu.Lock()
		defer mu.Unlock()
		v, ok := rows[q]
		if !ok {
			return nil, errors.New("unexpected query: " + q)
		}
		return v, nil
	}}
	return NewHealthService(peer, NewDashboardCache(), func() chronotime.Time { return now }), snaps(p, b, other), &rows
}
func TestSourceMonitorWorkloadStatsCurrentMemoryBaselinesAndNamespaces(t *testing.T) {
	service, snapshot, _ := healthFixture(t)
	stats, e := service.WorkloadStats(context.Background(), "c1", snapshot, nil, time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	if len(stats) != 2 || stats[0].Namespace != "ns" || stats[1].Namespace != "other" {
		t.Fatal(stats)
	}
	s := stats[0]
	if s.MemBytes != 185 || s.MemAvg != 90 || s.MemMax != 100 || s.MemMaxPod != "b" || s.MemPct != 100 || s.MemSampled != 2 || s.MemTrendPct == nil || math.Abs(*s.MemTrendPct-80) > 1e-9 {
		t.Fatal(s)
	}
	parts := PlanTotal(classifyNow(t).Unix(), 3600, 0)
	if s.RPS != float64(120*len(parts))/float64(PartsSecs(parts, classifyNow(t).Unix())) || s.ErrPct != 2.5 || s.RPSBaseline != .1 || s.LatencyKind != "p95" || s.LatencyMS != 100 || s.LatencyBaselineMS != 0 {
		t.Fatal(s)
	}
	if s.Restarts.OOM != 2 || s.Restarts.Crash != 3 || s.PodsDetail[0].Restarts.OOM != 2 || s.ChurnPlanned != 1 || s.ChurnUnknown != 2 || stats[1].Restarts.Probe != 4 {
		t.Fatal(stats)
	}
}
func TestSourceMonitorWorkloadStatsOptionalBaselineErrorsAndRequiredOrdering(t *testing.T) {
	now := classifyNow(t)
	fail := errors.New("latest failed")
	var mu sync.Mutex
	count := 0
	peer := totalsPeer{func(ctx context.Context, q string) ([]any, error) {
		mu.Lock()
		count++
		mu.Unlock()
		if strings.Contains(q, "FROM k8s_latest") {
			return nil, fail
		}
		return nil, errors.New("other query failed")
	}}
	service := NewHealthService(peer, NewDashboardCache(), func() chronotime.Time { return now })
	if _, e := service.WorkloadStats(context.Background(), "c1", Snapshot{}, nil, time.Hour); !errors.Is(e, fail) {
		t.Fatal(e)
	}
	if count < 5 {
		t.Fatal("source join-all independent reads", count)
	}
	peer.query = func(ctx context.Context, q string) ([]any, error) {
		if strings.Contains(q, "FROM k8s_latest") || strings.Contains(q, "FROM k8s_events") {
			return []any{}, nil
		}
		return nil, errors.New("baseline failed")
	}
	// Required current totals must still fail; empty baselines never turn that into success.
	service = NewHealthService(peer, NewDashboardCache(), func() chronotime.Time { return now })
	if _, e := service.WorkloadStats(context.Background(), "c1", Snapshot{}, nil, time.Hour); e == nil {
		t.Fatal("current totals failure hidden")
	}
}
func TestSourceMonitorHealthDigestListsCollectorAndDrift(t *testing.T) {
	service, snapshot, rows := healthFixture(t)
	recent := []any{map[string]any{"kind": "version", "namespace": "ns", "workload": "api", "reason": "1 → 2", "ts": "at"}, map[string]any{"kind": "churn", "workload": "api", "class": "planned", "detail": `{"planned_by":"Alice"}`}, map[string]any{"kind": "churn", "workload": "api", "class": "planned", "detail": `{"planned_by":"Bob"}`}}
	for i := 0; i < 25; i++ {
		recent = append(recent, map[string]any{"kind": "restart", "class": "oom", "namespace": "ns", "workload": "api", "pod": "a", "container": "main", "ts": "at", "reason": "OOMKilled", "exit_code": "137"})
	}
	*rows = cloneHealthFixtureRows(*rows)
	(*rows)[RecentRestartsSQL("c1", time.Hour, 500)] = recent
	ok := "ok"
	status := k8s.EmptyMonitorStatus("c1")
	status.LastCycleAt = &ok
	status.LastOKAt = &ok
	status.TransportUsed = "proxy"
	status.PodsSeen = 3
	digest, e := service.Health(context.Background(), k8s.Cluster{ID: "c1", Name: "test"}, status, snapshot, true, time.Hour, "1h")
	if e != nil {
		t.Fatal(e)
	}
	collector := digest["collector"].(map[string]any)
	if collector["ok"] != true || collector["enabled"] != true || collector["pods_seen"] != int64(3) {
		t.Fatal(collector)
	}
	restarts := digest["restarts"].(map[string]any)
	list := restarts["oom"].([]any)
	if len(list) != 20 || list[0].(map[string]any)["mem_limit"] != "100B" || len(restarts["crash"].([]any)) != 0 {
		t.Fatal(restarts)
	}
	churn := digest["churn"].([]any)
	if len(churn) != 1 || churn[0].(map[string]any)["pods"] != uint32(2) || churn[0].(map[string]any)["by"] != "Alice" {
		t.Fatal(churn)
	}
	dep := digest["deployments"].([]any)
	if len(dep) != 1 || dep[0].(map[string]any)["from"] != "1" || dep[0].(map[string]any)["to"] != "2" {
		t.Fatal(dep)
	}
	if digest["unplanned_restarts"] != uint32(9) || len(digest["drift"].([]any)) != 1 || digest["cluster"] != "test" {
		t.Fatal(digest)
	}
}
func cloneHealthFixtureRows(rows map[string][]any) map[string][]any {
	out := map[string][]any{}
	for k, v := range rows {
		out[k] = v
	}
	return out
}

func TestSourceMonitorOptionalBaselinesDegradeWithoutHidingCurrent(t *testing.T) {
	now := classifyNow(t)
	filter := " AND cluster_id = 'c1'"
	current := map[string]bool{}
	for _, p := range PlanTotal(now.Unix(), 3600, 0) {
		current[WideTotalsIn(p, WorkloadLevel, WorkloadLevel, filter)] = true
	}
	peer := totalsPeer{func(ctx context.Context, q string) ([]any, error) {
		if current[q] || strings.Contains(q, "FROM k8s_latest") || strings.Contains(q, "FROM k8s_events") {
			return []any{}, nil
		}
		return nil, errors.New("optional baseline unavailable")
	}}
	service := NewHealthService(peer, NewDashboardCache(), func() chronotime.Time { return now })
	rows, e := service.WorkloadStats(context.Background(), "c1", Snapshot{}, nil, time.Hour)
	if e != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
