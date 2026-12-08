package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSourceMonitorP95Interpolation(t *testing.T) {
	rows := []BucketDelta{{"0.1", 50}, {"0.5", 90}, {"1", 96}, {"+Inf", 100}}
	p := P95FromBuckets(rows)
	if p == nil || math.Abs(*p-(.5+.5*5/6)*1000) > .01 {
		t.Fatal(p)
	}
	if P95FromBuckets(nil) != nil || P95FromBuckets([]BucketDelta{{"+Inf", 0}}) != nil {
		t.Fatal("empty")
	}
	p = P95FromBuckets([]BucketDelta{{"0.25", 10}, {"+Inf", 100}})
	if p == nil || *p != 250 {
		t.Fatal(p)
	}
	if P95FromBuckets([]BucketDelta{{"bad", 100}, {" 1", 100}}) != nil {
		t.Fatal("untrimmed Rust f64 grammar")
	}
}
func TestSourceMonitorTotalsTypedRowsMergeAndLatency(t *testing.T) {
	a := TotalsFromRow(map[string]any{"n": "2", "pods": json.Number("3"), "mem_n": "2", "mem_sum": "10", "mem_max": "6", "last_mem_ts": "20", "last_mem": "5", "req": "8", "err": "1", "lat_sum": "0.6", "lat_cnt": "2", "hist": map[string]any{"0.1": "1", "+Inf": json.Number("2"), "bad": true}})
	if a.N != 2 || a.Pods != 3 || a.MemAvgPerPod() != 5 || a.Hist["bad"] != 0 {
		t.Fatal(a)
	}
	b := TotalsFromRow(map[string]any{"n": "3", "pods": "2", "mem_n": "1", "mem_sum": "3", "mem_max": "7", "last_mem_ts": "19", "last_mem": "99", "req": "2", "err": "1", "lat_sum": "0.3", "lat_cnt": "1", "hist": map[string]any{"0.1": "2", "+Inf": "4"}})
	a.Merge(b)
	if a.N != 5 || a.Pods != 3 || a.MemN != 3 || a.MemSum != 13 || a.MemMax != 7 || a.MemLast != 5 || a.MemLastTS != 20 || a.Req != 10 || a.Err != 2 || a.Hist["+Inf"] != 6 {
		t.Fatal(a)
	}
	newer := Totals{MemLastTS: 21, MemLast: 4}
	a.Merge(newer)
	if a.MemLast != 4 {
		t.Fatal(a)
	}
	kind, ms := a.Latency()
	if kind != "p95" || ms != 100 {
		t.Fatal(kind, ms)
	}
	avg := Totals{LatSum: .6, LatCnt: 2}
	kind, ms = avg.Latency()
	if kind != "avg" || ms != 300 {
		t.Fatal(kind, ms)
	}
	kind, ms = (Totals{}).Latency()
	if kind != "" || ms != 0 || (Totals{}).MemAvgPerPod() != 0 {
		t.Fatal(kind, ms)
	}
	bad := TotalsFromRow(map[string]any{"req": " 3", "mem_sum": true})
	if bad.Req != 0 || bad.MemSum != 0 {
		t.Fatal(bad)
	}
}

type totalsPeer struct {
	query func(context.Context, string) ([]any, error)
}

func (p totalsPeer) Available() bool                                        { return true }
func (p totalsPeer) Exec(context.Context, string) error                     { panic("unexpected exec") }
func (p totalsPeer) InsertNDJSON(context.Context, string, string) error     { panic("unexpected insert") }
func (p totalsPeer) QueryRows(ctx context.Context, q string) ([]any, error) { return p.query(ctx, q) }
func TestSourceMonitorClosedQueryCacheAndFreshOpenReads(t *testing.T) {
	now := time.Unix(1790001234, 0)
	cache := NewDashboardCache()
	cache.now = func() time.Time { return now }
	calls := 0
	peer := totalsPeer{func(context.Context, string) ([]any, error) { calls++; return []any{map[string]any{"x": "value"}}, nil }}
	q := NewQueryService(peer, cache)
	span := PlanWSpan(now.Unix(), 25*3600, 3600, nil)
	first, e := q.QuerySpan(context.Background(), span, now.Unix(), "closed")
	if e != nil {
		t.Fatal(e)
	}
	first[0].(map[string]any)["x"] = "changed"
	rows, e := q.QuerySpan(context.Background(), span, now.Unix(), "closed")
	if e != nil || calls != 1 || rows[0].(map[string]any)["x"] != "value" {
		t.Fatal(rows, e, calls)
	}
	now = time.Unix((now.Unix()/3600+1)*3600, 0)
	if _, e = q.QuerySpan(context.Background(), span, now.Unix(), "closed"); e != nil || calls != 2 {
		t.Fatal(e, calls)
	}
	open := PlanWSpan(now.Unix(), 3600, 0, nil)
	for i := 0; i < 2; i++ {
		q.QuerySpan(context.Background(), open, now.Unix(), "open")
	}
	if calls != 4 {
		t.Fatal(calls)
	}
	fail := errors.New("upstream")
	q = NewQueryService(totalsPeer{func(context.Context, string) ([]any, error) { return nil, fail }}, cache)
	if _, e = q.QuerySpan(context.Background(), span, now.Unix(), "failure"); !errors.Is(e, fail) {
		t.Fatal(e)
	}
	if _, ok := cache.GetClosed("failure"); ok {
		t.Fatal("cached failure")
	}
}
func TestSourceMonitorWideTotalsJoinAllAndMergeInPartOrder(t *testing.T) {
	parts := PlanTotal(1790001234, 3600, 0)
	var mu sync.Mutex
	count := 0
	all := make(chan struct{})
	peer := totalsPeer{func(ctx context.Context, q string) ([]any, error) {
		mu.Lock()
		count++
		if count == len(parts) {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return []any{map[string]any{"cluster_id": "c", "namespace": "n", "workload": "w", "pod": "ignored", "n": "1", "req": "2", "pods": "1"}}, nil
	}}
	service := NewQueryService(peer, NewDashboardCache())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, e := service.WideTotals(ctx, parts, 1790001234, WorkloadLevel, WorkloadLevel, "")
	if e != nil {
		t.Fatal(e)
	}
	key := RowKey{"c", "n", "w", ""}
	if len(got) != 1 || got[key].N != 3 || got[key].Req != 6 || got[key].Pods != 1 {
		t.Fatal(got)
	}
	firstErr := errors.New("first part")
	lastErr := errors.New("last part")
	mu.Lock()
	count = 0
	mu.Unlock()
	peer.query = func(ctx context.Context, q string) ([]any, error) {
		mu.Lock()
		count++
		mu.Unlock()
		if strings.Contains(q, "t >= toDateTime("+fmt.Sprint(parts[0].From)+")") {
			return nil, firstErr
		}
		return nil, lastErr
	}
	service = NewQueryService(peer, NewDashboardCache())
	if _, e = service.WideTotals(ctx, parts, 1790001234, WorkloadLevel, WorkloadLevel, ""); !errors.Is(e, firstErr) {
		t.Fatal(e)
	}
	if count != 3 {
		t.Fatal("early error canceled remaining reads", count)
	}
}
