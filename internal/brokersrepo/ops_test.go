package brokersrepo

import (
	"context"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T) (*state.Store, *OpsRepo) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "brokers.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, NewOps(s)
}
func stamp(t *testing.T, s string) chronotime.Time {
	t.Helper()
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func missing(e error) bool { var c core.Error; return errors.As(e, &c) && c.Kind == core.NotFound }
func TestSourceLagAlertCRUD(t *testing.T) {
	_, r := fixture(t)
	ctx := context.Background()
	a, e := r.CreateAlert(ctx, NewLagAlert{ClusterID: "cluster", Topic: "orders", GroupName: "consumer-1", Threshold: 1000})
	if e != nil {
		t.Fatal(e)
	}
	if a.Topic != "orders" || a.Threshold != 1000 || !a.Enabled {
		t.Fatal(a)
	}
	list, e := r.ListAlerts(ctx, "cluster")
	if e != nil || len(list) != 1 || list[0].ID != a.ID {
		t.Fatal(list, e)
	}
	if e = r.DeleteAlert(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	list, e = r.ListAlerts(ctx, "cluster")
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	if e = r.DeleteAlert(ctx, a.ID); !missing(e) {
		t.Fatal(e)
	}
}
func TestSourceReplayEvidenceRoundtrip(t *testing.T) {
	_, r := fixture(t)
	ctx := context.Background()
	a, e := r.RecordReplay(ctx, "cluster", "dlq-orders", "orders", 1, []any{map[string]any{"partition": 0, "offset": 42, "outcome": "ok"}})
	if e != nil || a.SourceTopic != "dlq-orders" || a.Count != 1 {
		t.Fatal(a, e)
	}
	list, e := r.RecentReplays(ctx, "cluster", 10)
	if e != nil || len(list) != 1 || list[0].ID != a.ID || a.Status != "done" {
		t.Fatal(list, a, e)
	}
}
func TestSourceReplayLifecycleAndInterruptedSweep(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	run, e := r.StartReplay(ctx, "cluster", "dlq", "orders")
	if e != nil || run.Status != "running" || run.Count != 0 {
		t.Fatal(run, e)
	}
	if e = r.UpdateReplay(ctx, run.ID, 2, []any{map[string]any{"offset": 1}, map[string]any{"offset": 2}}, "running"); e != nil {
		t.Fatal(e)
	}
	done, e := r.StartReplay(ctx, "cluster", "dlq", "orders")
	if e != nil {
		t.Fatal(e)
	}
	if e = r.UpdateReplay(ctx, done.ID, 0, []any{}, "done"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec("UPDATE broker_replays SET created_at=?", "2030-01-01T00:00:00+00:00"); e != nil {
		t.Fatal(e)
	}
	if n, e := r.MarkInterruptedReplays(ctx, stamp(t, "2029-01-01T00:00:00+00:00")); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if n, e := r.MarkInterruptedReplays(ctx, stamp(t, "2031-01-01T00:00:00+00:00")); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	a, e := r.GetReplay(ctx, run.ID)
	if e != nil || a.Status != "interrupted" || a.Count != 2 {
		t.Fatal(a, e)
	}
	a, e = r.GetReplay(ctx, done.ID)
	if e != nil || a.Status != "done" {
		t.Fatal(a, e)
	}
	if e = r.UpdateReplay(ctx, "missing", 0, []any{}, "done"); !missing(e) {
		t.Fatal(e)
	}
}
func TestCrossClusterAlertDeletionIsAtomic(t *testing.T) {
	_, r := fixture(t)
	ctx := context.Background()
	a, e := r.CreateAlert(ctx, NewLagAlert{ClusterID: "other-cluster", Topic: "orders", GroupName: "g", Threshold: 1})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteAlertForCluster(ctx, "url-cluster", a.ID); !missing(e) {
		t.Fatalf("foreign-cluster deletion must be rejected: %v", e)
	}
	retained, e := r.GetAlert(ctx, a.ID)
	if e != nil || retained.ClusterID != "other-cluster" {
		t.Fatal(retained, e)
	}
	if e = r.DeleteAlertForCluster(ctx, "other-cluster", a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetAlert(ctx, a.ID); !missing(e) {
		t.Fatal(e)
	}
}
func TestSourceOpsOrderingNullAndFailure(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	for _, v := range []NewLagAlert{{"cluster", "z", "b", -1}, {"cluster", "a", "z", 0}, {"cluster", "a", "a", 1}} {
		if _, e := r.CreateAlert(ctx, v); e != nil {
			t.Fatal(e)
		}
	}
	list, e := r.ListAlerts(ctx, "cluster")
	if e != nil || len(list) != 3 || list[0].GroupName != "a" || list[1].GroupName != "z" || list[2].Topic != "z" {
		t.Fatal(list, e)
	}
	if _, e = s.Writer.Exec("UPDATE broker_lag_alerts SET created_at='invalid' WHERE id=?", list[1].ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ListAlerts(ctx, "cluster"); e == nil {
		t.Fatal("bad row must fail list")
	}
	a, e := r.RecordReplay(ctx, "cluster", "s", "t", -1, nil)
	if e != nil || a.EvidenceJSON != "null" {
		t.Fatal(a, e)
	}
	if list, e := r.RecentReplays(ctx, "cluster", -1); e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
}
