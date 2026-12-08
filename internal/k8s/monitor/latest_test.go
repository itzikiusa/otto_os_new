package monitor

import (
	"context"
	"encoding/json"
	"otto/internal/k8s"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourceLatestSnapshotStampMustMatchAndParseGarbage(t *testing.T) {
	cache := NewLatestSnapshots()
	s := snaps(snap("p", "api-1234567890", 0, "", 0))
	raw, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	if got := ParseSnapshot(string(raw)); !reflect.DeepEqual(got, s) {
		t.Fatal(got)
	}
	cache.Publish("cluster", ptr("a"), &s)
	if got := cache.Get("cluster", ptr("a")); got == nil || len(*got) != 1 {
		t.Fatal(got)
	}
	if cache.Get("cluster", ptr("b")) != nil || cache.Get("cluster", nil) != nil {
		t.Fatal("older cycle served")
	}
	cache.Forget("cluster")
	if cache.Get("cluster", ptr("a")) != nil {
		t.Fatal("forget")
	}
	for _, raw := range []string{"not json", "null", `{"ns/p":{}}`} {
		if len(ParseSnapshot(raw)) != 0 {
			t.Fatal(raw)
		}
	}
	empty := Snapshot{}
	cache.Publish("none", nil, &empty)
	if cache.Get("none", nil) == nil {
		t.Fatal("source None stamp equality")
	}
}
func TestSourceLatestLoadActualOwnedStoreUsesStoredStampAndCache(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	_, e = k8s.NewClustersRepo(store).Create(ctx, k8s.NewCluster{ID: "c", Name: "cluster", Source: k8s.Kubeconfig, ContextName: "ctx"})
	if e != nil {
		t.Fatal(e)
	}
	repo := k8s.NewMonitorRepo(store)
	cache := NewLatestSnapshots()
	if got := cache.Load(ctx, repo, "missing", nil); got == nil || len(*got) != 0 || cache.Get("missing", nil) != nil {
		t.Fatal("missing row must not publish", got)
	}
	s := snaps(snap("p", "api-1234567890", 0, "", 0))
	raw, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	row := k8s.EmptyMonitorStatus("c")
	row.LastCycleAt = ptr("stored-b")
	if e = repo.UpsertStatusWithSnapshotString(ctx, row, string(raw)); e != nil {
		t.Fatal(e)
	}
	got := cache.Load(ctx, repo, "c", ptr("requested-a"))
	if got == nil || !reflect.DeepEqual(*got, s) || cache.Get("c", ptr("requested-a")) != nil || cache.Get("c", ptr("stored-b")) != got {
		t.Fatal("source publishes DB stamp, not requested stamp", got)
	}
	if e = store.Reader.Close(); e != nil {
		t.Fatal(e)
	}
	if cached := cache.Load(ctx, repo, "c", ptr("stored-b")); cached != got {
		t.Fatal("cache did not bypass closed DB")
	}
	cache.Forget("c")
	if unavailable := cache.Load(ctx, repo, "c", ptr("stored-b")); unavailable == nil || len(*unavailable) != 0 || cache.Get("c", ptr("stored-b")) != nil {
		t.Fatal("DB error must not publish", unavailable)
	}
}
