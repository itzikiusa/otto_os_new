package k8s

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/core"
)

func TestMonitorRepoConfigStatusSnapshotAndCascade(t *testing.T) {
	ctx := context.Background()
	store := clusterStore(t)
	clusters := NewClustersRepo(store)
	if _, e := clusters.Create(ctx, newCluster("c1", Imported)); e != nil {
		t.Fatal(e)
	}
	r := NewMonitorRepo(store)
	if got, e := r.GetConfig(ctx, "c1"); e != nil || got != nil {
		t.Fatal(got, e)
	}
	row := DefaultMonitorConfig("c1")
	if row.Enabled || row.IntervalSecs != 60 || row.Concurrency != 8 || row.RetentionDays != 14 || row.SeriesCap != 1500 || !row.MetricsServer || row.RequestLabels || row.Transport != "auto" {
		t.Fatal(row)
	}
	row.Enabled = true
	row.Probes = json.RawMessage(`[{"name":"info","port":9000,"path":"/actuator/info","format":"json"}]`)
	saved, e := r.UpsertConfig(ctx, row)
	if e != nil || !saved.Enabled || !strings.Contains(string(saved.Probes), `"port":9000`) {
		t.Fatal(saved, e)
	}
	all, e := r.ListEnabled(ctx)
	if e != nil || len(all) != 1 {
		t.Fatal(all, e)
	}
	row.Enabled = false
	if _, e = r.UpsertConfig(ctx, row); e != nil {
		t.Fatal(e)
	}
	all, e = r.ListEnabled(ctx)
	if e != nil || len(all) != 0 {
		t.Fatal(all, e)
	}
	status := EmptyMonitorStatus("c1")
	status.PodsSeen = 5
	status.MetricsServer = "forbidden: x"
	status.Snapshot = json.RawMessage(`{"ns/p":{"phase":"Running"}}`)
	if e = r.UpsertStatusKeepSnapshot(ctx, status); e != nil {
		t.Fatal(e)
	}
	status.CycleMS = 42
	status.Snapshot = json.RawMessage(`{}`)
	if e = r.UpsertStatusKeepSnapshot(ctx, status); e != nil {
		t.Fatal(e)
	}
	got, e := r.GetStatus(ctx, "c1")
	if e != nil || got.CycleMS != 42 || string(got.Snapshot) != `{"ns/p":{"phase":"Running"}}` {
		t.Fatal(got, e)
	}
	status.LastCycleAt = ptr("2026-10-03T10:00:00.000Z")
	raw := `{"ns/p":{"phase":"Running"}}`
	if e = r.UpsertStatusWithSnapshotString(ctx, status, raw); e != nil {
		t.Fatal(e)
	}
	meta, e := r.GetStatusMeta(ctx, "c1")
	if e != nil || meta.PodsSeen != 5 || string(meta.Snapshot) != "null" {
		t.Fatal(meta, e)
	}
	snapshot, e := r.GetSnapshotJSON(ctx, "c1")
	if e != nil || snapshot.JSON != raw || snapshot.LastCycleAt == nil || *snapshot.LastCycleAt != *status.LastCycleAt {
		t.Fatal(snapshot, e)
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "snapshot") {
		t.Fatal("internal snapshot leaked", string(encoded))
	}
	if e = r.UpsertStatus(ctx, status); e != nil {
		t.Fatal(e)
	}
	got, e = r.GetStatus(ctx, "c1")
	if e != nil || string(got.Snapshot) != "{}" {
		t.Fatal(got, e)
	}
	if _, e = store.Writer.ExecContext(ctx, `UPDATE k8s_monitor_configs SET namespaces_json='invalid',probes_json='invalid',exclusions_json='invalid',enabled=2 WHERE cluster_id='c1'`); e != nil {
		t.Fatal(e)
	}
	savedp, e := r.GetConfig(ctx, "c1")
	if e != nil || !savedp.Enabled || string(savedp.Namespaces) != "[]" || string(savedp.Probes) != "[]" || string(savedp.Exclusions) != "[]" {
		t.Fatal(savedp, e)
	}
	all, e = r.ListEnabled(ctx)
	if e != nil || len(all) != 0 {
		t.Fatal("source list enabled is =1", all, e)
	}
	if _, e = clusters.Delete(ctx, "c1"); e != nil {
		t.Fatal(e)
	}
	if got, e := r.GetConfig(ctx, "c1"); e != nil || got != nil {
		t.Fatal("cascade", got, e)
	}
}

func TestMonitorDeleteRetainsSourceSeparateCommitFailure(t *testing.T) {
	ctx := context.Background()
	store := clusterStore(t)
	if _, e := NewClustersRepo(store).Create(ctx, newCluster("c1", Imported)); e != nil {
		t.Fatal(e)
	}
	r := NewMonitorRepo(store)
	if _, e := r.UpsertConfig(ctx, DefaultMonitorConfig("c1")); e != nil {
		t.Fatal(e)
	}
	if e := r.UpsertStatus(ctx, EmptyMonitorStatus("c1")); e != nil {
		t.Fatal(e)
	}
	if _, e := store.Writer.ExecContext(ctx, `CREATE TRIGGER fixture_reject_status_delete BEFORE DELETE ON k8s_monitor_status BEGIN SELECT RAISE(FAIL,'synthetic deletion failure'); END`); e != nil {
		t.Fatal(e)
	}
	errorKind(t, r.Delete(ctx, "c1"), core.Internal)
	if got, e := r.GetConfig(ctx, "c1"); e != nil || got != nil {
		t.Fatal("config delete must have committed before failed status delete", got, e)
	}
	if got, e := r.GetStatus(ctx, "c1"); e != nil || got == nil {
		t.Fatal(got, e)
	}
}

func TestPodActionsUpsertScopedCollisionFiltersInvalidRowsAndDelete(t *testing.T) {
	ctx := context.Background()
	store := clusterStore(t)
	clusters := NewClustersRepo(store)
	for _, id := range []string{"c1", "c2"} {
		if _, e := clusters.Create(ctx, newCluster(id, Kubeconfig)); e != nil {
			t.Fatal(e)
		}
	}
	repo := NewPodActionsRepo(store)
	input := UpsertPodAction{ClusterID: "c1", Namespace: "shop", WorkloadKind: "deployment", Workload: "api", Name: "Set level", Method: "POST", Port: 8081, Path: "/actuator/loggers/{{logger}}", Headers: map[string]string{"Content-Type": "application/json"}, BodyTemplate: ptr(`{"configuredLevel":"{{level}}"}`)}
	a, e := repo.Upsert(ctx, input)
	if e != nil || a.Port != 8081 || a.Headers["Content-Type"] != "application/json" || a.BodyTemplate == nil || !strings.Contains(*a.BodyTemplate, "{{level}}") {
		t.Fatal(a, e)
	}
	input.ID = &a.ID
	input.Name = "Renamed"
	renamed, e := repo.Upsert(ctx, input)
	if e != nil || renamed.ID != a.ID || renamed.Name != "Renamed" {
		t.Fatal(renamed, e)
	}
	input.ClusterID = "c2"
	_, e = repo.Upsert(ctx, input)
	errorKind(t, e, core.NotFound)
	original, e := repo.Get(ctx, "c1", a.ID)
	if e != nil || original.ClusterID != "c1" {
		t.Fatal(original, e)
	}
	all, e := repo.List(ctx, "c1", PodActionFilter{})
	if e != nil || len(all) != 1 {
		t.Fatal(all, e)
	}
	none, e := repo.List(ctx, "c1", PodActionFilter{Workload: ptr("other")})
	if e != nil || len(none) != 0 {
		t.Fatal(none, e)
	}
	if _, e = store.Writer.ExecContext(ctx, `UPDATE k8s_pod_actions SET headers_json='{"ok":"yes","bad":4}',port=70000 WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	got, e := repo.Get(ctx, "c1", a.ID)
	if e != nil || got.Port != 0 || len(got.Headers) != 0 {
		t.Fatal("source invalid headers resets whole map and u16 overflow zero", got, e)
	}
	if removed, e := repo.Delete(ctx, "c1", a.ID); e != nil || !removed {
		t.Fatal(removed, e)
	}
	if removed, e := repo.Delete(ctx, "c1", a.ID); e != nil || removed {
		t.Fatal(removed, e)
	}
	input.ID = nil
	input.ClusterID = "c1"
	if _, e = repo.Upsert(ctx, input); e != nil {
		t.Fatal(e)
	}
	if _, e = clusters.Delete(ctx, "c1"); e != nil {
		t.Fatal(e)
	}
	all, e = repo.List(ctx, "c1", PodActionFilter{})
	if e != nil || len(all) != 0 {
		t.Fatal("cascade", all, e)
	}
}
