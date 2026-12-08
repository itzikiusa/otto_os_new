package monitor

import (
	"context"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/k8s"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func collectorPod() PodSnap {
	p := DefaultPodSnap()
	p.Namespace = "mscasino"
	p.Name = "auditlog-7c8dc556fb-fpzfd"
	p.Phase = "Running"
	p.Ready = true
	p.WorkloadKind = "deployment"
	p.Workload = "auditlog"
	p.Containers = map[string]ContainerSnap{"auditlog": {Restarts: 2}}
	p.MemLimit = 256 * 1024 * 1024
	p.CPURequest = 100
	p.Created = "2026-09-01T00:00:00Z"
	return p
}
func TestSourceMonitorCollectorSamplesStatusAndMetricsNDJSON(t *testing.T) {
	p := collectorPod()
	at, e := chronotime.ParseRFC3339("2016-12-31T23:59:60.123456Z")
	if e != nil {
		t.Fatal(e)
	}
	nd := SamplesNDJSON("c1", at, p, "auditlog", []Sample{wideSample("mem_sys_bytes", 1, "version", "actual")}, map[string]string{"version": "old", "extra": "x"})
	var row map[string]any
	if e = json.Unmarshal([]byte(nd), &row); e != nil {
		t.Fatal(e)
	}
	if row["workload"] != "auditlog" || row["workload_kind"] != "deployment" || row["cluster_id"] != "c1" || row["metric"] != "mem_sys_bytes" || row["ts"] != "2016-12-31T23:59:60.123Z" || row["labels"].(map[string]any)["version"] != "actual" || !strings.Contains(nd, `"value":1.0`) {
		t.Fatal(nd)
	}
	samples := MetricsServerSamples([][2]int64{{100, 300}, {20, 50}})
	if len(samples) != 2 || samples[0].Metric != "cpu_millis" || samples[0].Value != 120 || samples[1].Metric != "mem_working_set_bytes" || samples[1].Value != 350 {
		t.Fatal(samples)
	}
	status := StatusSamples(p, classifyNow(t))
	if len(status) != 6 || status[0].Value != 2 || status[3].Value != 256*1024*1024 || status[5].Value <= 0 {
		t.Fatal(status)
	}
	for i, s := range status {
		if s.Metric != StatusMetrics[i] {
			t.Fatal(status)
		}
	}
	old := p
	if StatusChanged(p, &old) || !StatusChanged(p, nil) {
		t.Fatal("new/identical")
	}
	p.Created = "future"
	if StatusChanged(p, &old) {
		t.Fatal("age changes ignored")
	}
	p.Ready = false
	if !StatusChanged(p, &old) {
		t.Fatal("ready change")
	}
}
func TestSourceMonitorCollectorEventsNDJSONAndHintWatch(t *testing.T) {
	now := classifyNow(t)
	c := Classified{Kind: "restart", Class: Oom, Namespace: "ns", WorkloadKind: "deployment", Workload: "frb", Pod: "frb-1", Container: "frb", Reason: "OOMKilled", ExitCode: 137, PlannedBy: "otto:user", NextRestarts: 1, At: "2026-09-05T08:00:00Z"}
	ev := EventHint{Namespace: "ns", Reason: "OOMKilling", Message: "Memory cgroup out of memory", At: now, InvolvedKind: "Pod", InvolvedName: "frb-1"}
	nd := EventsNDJSON("c1", now, []Classified{c}, []EventHint{ev}, Snapshot{})
	lines := strings.Split(strings.TrimSpace(nd), "\n")
	if len(lines) != 2 {
		t.Fatal(nd)
	}
	var first, second map[string]any
	json.Unmarshal([]byte(lines[0]), &first)
	json.Unmarshal([]byte(lines[1]), &second)
	if first["class"] != "oom" || first["actor"] != "user" || first["exit_code"] != float64(137) || second["kind"] != "k8s_event" || second["workload"] != "" {
		t.Fatal(nd)
	}
	var detail map[string]any
	json.Unmarshal([]byte(first["detail"].(string)), &detail)
	if detail["next_restarts"] != float64(1) {
		t.Fatal(detail)
	}
	raw := `{"items":[{"reason":"OOMKilling","message":"m","lastTimestamp":"2026-09-05T08:00:00Z","involvedObject":{"kind":"Pod","name":"p","namespace":"ns"}},{"reason":"Scheduled","lastTimestamp":"2026-09-05T08:00:00Z"},{"reason":"Killing","lastTimestamp":"2026-09-05T07:00:00Z"}]}`
	list, e := decodeValue([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	since, _ := chronotime.ParseRFC3339("2026-09-05T07:30:00Z")
	h := ParseEventHints(list, &since)
	if len(h) != 1 || h[0].Reason != "OOMKilling" || h[0].Namespace != "ns" || len(ParseEventHints(list, nil)) != 2 {
		t.Fatal(h)
	}
	body := `{"type":"ADDED","object":{"reason":"BackOff","lastTimestamp":"2030-01-02T12:00:00Z","metadata":{"namespace":"ns","resourceVersion":"41"}}}` + "\n" + `{"type":"MODIFIED","object":{"reason":"Pulled","lastTimestamp":"2030-01-02T12:00:00Z","metadata":{"resourceVersion":"42"}}}` + "\ninvalid\n"
	watch, ok := ParseEventWatch(body, nil)
	if !ok || len(watch.Hints) != 1 || watch.ResourceVersion == nil || *watch.ResourceVersion != "42" {
		t.Fatal(watch, ok)
	}
	if _, ok = ParseEventWatch(`{"type":"ERROR","object":{"kind":"Status","code":410}}`, nil); ok {
		t.Fatal("expired watch not relisted")
	}
	empty, ok := ParseEventWatch("", nil)
	if !ok || empty.ResourceVersion != nil || len(empty.Hints) != 0 {
		t.Fatal(empty, ok)
	}
}
func TestSourceMonitorCollectorTransportBackoffAndMetricsState(t *testing.T) {
	for _, tc := range []struct {
		interval time.Duration
		failures uint32
		want     time.Duration
	}{{time.Minute, 1, 2 * time.Minute}, {time.Minute, 2, 4 * time.Minute}, {time.Minute, ^uint32(0), 15 * time.Minute}, {30 * time.Minute, 10, 30 * time.Minute}} {
		if got := FailureBackoff(tc.interval, tc.failures); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	var decision *transportDecision
	now := time.Now()
	if cachedTransport(decision, Auto, now) != nil {
		t.Fatal("emptycache")
	}
	rememberTransport(&decision, Auto, UsedProxy, now)
	if v := cachedTransport(decision, Auto, now.Add(59*time.Minute)); v == nil || *v != UsedProxy {
		t.Fatal(v)
	}
	if cachedTransport(decision, Auto, now.Add(time.Hour)) != nil || cachedTransport(decision, PortForward, now) != nil {
		t.Fatal("cache boundary/config")
	}
	if NeedsPurge(14, 14) || NeedsPurge(30, 14) || !NeedsPurge(7, 14) || !NeedsPurge(0, 14) {
		t.Fatal("purgekeep")
	}
	if e := metricsDenial(401); e == nil || e.(core.Error).Kind != core.Unauthorized {
		t.Fatal(e)
	}
	if e := metricsDenial(403); e == nil || e.(core.Error).Kind != core.Forbidden {
		t.Fatal(e)
	}
	if metricsDenial(200) != nil || metricsDenial(503) != nil {
		t.Fatal("non-denial")
	}
	forbidden := "cluster RBAC"
	if metricsServerState("ok", &forbidden, true) != "ok" || metricsServerState("missing", &forbidden, true) != "forbidden: cluster RBAC" || !strings.HasPrefix(metricsServerState("missing", nil, true), "forbidden: credentials rejected") {
		t.Fatal("metrics priority")
	}
}
func TestSourceMonitorCollectorStoreStatusChangesAndPersistOutcome(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	_, e = k8s.NewClustersRepo(store).Create(ctx, k8s.NewCluster{ID: "c1", Name: "C", Source: k8s.Imported, ContextName: "ctx"})
	if e != nil {
		t.Fatal(e)
	}
	repo := k8s.NewMonitorRepo(store)
	st := k8s.EmptyMonitorStatus("c1")
	snapshot := snaps(collectorPod())
	equal := snaps(collectorPod())
	if written, e := storeStatus(ctx, repo, st, &snapshot, nil); e != nil || !written {
		t.Fatal(written, e)
	}
	st.CycleMS = 77
	if written, e := storeStatus(ctx, repo, st, &equal, &snapshot); e != nil || written {
		t.Fatal(written, e)
	}
	if written, e := storeStatus(ctx, repo, st, nil, &snapshot); e != nil || written {
		t.Fatal(written, e)
	}
	row, e := repo.GetStatus(ctx, "c1")
	if e != nil || row.CycleMS != 77 || len(ParseSnapshot(string(row.Snapshot))) != 1 {
		t.Fatal(row, e)
	}
	changed := snaps(collectorPod())
	pod := changed["mscasino/auditlog-7c8dc556fb-fpzfd"]
	pod.Phase = "Failed"
	changed["mscasino/auditlog-7c8dc556fb-fpzfd"] = pod
	latest := NewLatestSnapshots()
	st.LastCycleAt = ptr("new")
	if e = PersistOutcome(ctx, repo, latest, CycleOutcome{Status: st, Snapshot: &changed}); e != nil {
		t.Fatal(e)
	}
	cached := latest.Get("c1", st.LastCycleAt)
	if cached == nil || (*cached)["mscasino/auditlog-7c8dc556fb-fpzfd"].Phase != "Failed" {
		t.Fatal(cached)
	}
}
