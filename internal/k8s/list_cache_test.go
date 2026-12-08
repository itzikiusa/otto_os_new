package k8s

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestListCacheTouchThrottlesWritesAndFailedAttempt(t *testing.T) {
	ctx := context.Background()
	store := clusterStore(t)
	repo := NewClustersRepo(store)
	if _, e := repo.Create(ctx, newCluster("a", Imported)); e != nil {
		t.Fatal(e)
	}
	for _, sql := range []string{`CREATE TABLE touch_events(n INTEGER)`, `CREATE TRIGGER record_touch AFTER UPDATE OF last_used_at ON k8s_clusters BEGIN INSERT INTO touch_events VALUES(1); END`} {
		if _, e := store.Writer.ExecContext(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	cache := NewListCache()
	now := time.Now()
	cache.now = func() time.Time { return now }
	cache.TouchThrottled(ctx, repo, "a")
	cache.TouchThrottled(ctx, repo, "a")
	count := func() int {
		var n int
		if e := store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM touch_events`).Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	if count() != 1 {
		t.Fatal(count())
	}
	now = now.Add(ListTouchEvery - time.Nanosecond)
	cache.TouchThrottled(ctx, repo, "a")
	if count() != 1 {
		t.Fatal("early write")
	}
	now = now.Add(time.Nanosecond)
	cache.TouchThrottled(ctx, repo, "a")
	if count() != 2 {
		t.Fatal("missing boundary write")
	}
	if _, e := store.Writer.ExecContext(ctx, `CREATE TRIGGER fail_touch BEFORE UPDATE OF last_used_at ON k8s_clusters BEGIN SELECT RAISE(FAIL,'injected touch failure'); END`); e != nil {
		t.Fatal(e)
	}
	now = now.Add(ListTouchEvery)
	cache.TouchThrottled(ctx, repo, "a")
	if _, e := store.Writer.ExecContext(ctx, `DROP TRIGGER fail_touch`); e != nil {
		t.Fatal(e)
	}
	cache.TouchThrottled(ctx, repo, "a")
	if count() != 2 {
		t.Fatal("failed write was not throttled")
	}
	now = now.Add(ListTouchEvery)
	cache.TouchThrottled(ctx, repo, "a")
	if count() != 3 {
		t.Fatal(count())
	}
}

func TestListVersionMatchesActualRustOracle(t *testing.T) {
	uid := Row{UID: "uid-1", ResourceVersion: "rv-7"}
	metric := uid
	metric.CPU = int64ptr(14)
	metric.Mem = int64ptr(1572863)
	quantized := uid
	quantized.CPU = int64ptr(5)
	quantized.Mem = int64ptr(1048576)
	fallback := Row{Namespace: "ns", Name: "pod", Status: "Running", Ready: ptr("1/1"), Restarts: int64ptr(2), Extra: map[string]string{"z": "last", "a": "first"}, CreatedAt: int64ptr(1700000000)}
	for _, tc := range []struct {
		label   string
		rows    []Row
		metrics bool
		want    string
	}{
		{"empty-false", nil, false, "5cf939d3792b0487"}, {"empty-true", nil, true, "813761922018bdd4"}, {"uid-rv", []Row{uid}, false, "6ac49b80eca30d30"}, {"metric", []Row{metric}, true, "79ea1f1c907a4601"}, {"quantized", []Row{quantized}, true, "79ea1f1c907a4601"}, {"fallback", []Row{fallback}, false, "5aa88444158cc561"}, {"uid-fallback", []Row{uid, fallback}, true, "7c504e437d429a1e"}, {"fallback-uid", []Row{fallback, uid}, true, "bb0c3526a417ff68"},
	} {
		if got := ListVersion("pods", tc.rows, tc.metrics); got != tc.want {
			t.Fatalf("%s got%s want%s", tc.label, got, tc.want)
		}
	}
	a := BuildListed("pods", []Row{uid}, true)
	uid.AgeSeconds = 999
	b := BuildListed("pods", []Row{uid}, true)
	if a.Version != b.Version {
		t.Fatal("age invalidated content version")
	}
	var body map[string]any
	if e := json.Unmarshal([]byte(a.Body), &body); e != nil {
		t.Fatal(e)
	}
	item := body["items"].([]any)[0].(map[string]any)
	if body["kind"] != "pods" || body["has_metrics"] != true || body["version"] != a.Version || item["uid"] != nil {
		t.Fatal(body)
	}
	empty := BuildListed("pods", nil, false)
	if strings.Contains(empty.Body, `"items":null`) {
		t.Fatal(empty.Body)
	}
}
func TestListCacheKeysExpiryCapacityForgetAndETags(t *testing.T) {
	a := ListCacheKey("c", "pods", ptr(" ns "), nil, nil, true)
	b := ListCacheKey("c", "pods", ptr("ns"), nil, nil, false)
	if a == b || a != ListCacheKey("c", "pods", ptr("ns"), ptr(" "), ptr(""), true) {
		t.Fatal(a, b)
	}
	cache := NewListCache()
	now := time.Now()
	cache.now = func() time.Time { return now }
	value := BuildListed("pods", nil, false)
	cache.Put(a, value)
	if cache.Get(a) == nil || cache.Get(b) != nil {
		t.Fatal("wrong key")
	}
	now = now.Add(ListTTL - time.Nanosecond)
	if cache.Get(a) == nil {
		t.Fatal("early expiry")
	}
	now = now.Add(time.Nanosecond)
	if cache.Get(a) != nil {
		t.Fatal("missing boundary expiry")
	}
	cache.Put(a, value)
	cache.Put(ListCacheKey("other", "pods", nil, nil, nil, false), value)
	cache.ForgetCluster("c")
	if cache.Get(a) != nil || cache.Get(ListCacheKey("other", "pods", nil, nil, nil, false)) == nil {
		t.Fatal("cluster invalidation escaped boundary")
	}
	cache = NewListCache()
	for i := 0; i < ListCapacity; i++ {
		cache.Put(string(rune(i)), value)
	}
	if len(cache.entries) != ListCapacity {
		t.Fatal(len(cache.entries))
	}
	cache.Put("clear-at-cap", value)
	if len(cache.entries) != 1 {
		t.Fatal(len(cache.entries))
	}
	for _, s := range []string{`"abc"`, `W/"abc"`, `"x", "abc"`, `*`} {
		if !ListETagMatches(s, "abc") {
			t.Fatal(s)
		}
	}
	for _, s := range []string{`"abd"`, ``, `w/"abc"`} {
		if ListETagMatches(s, "abc") {
			t.Fatal(s)
		}
	}
}
