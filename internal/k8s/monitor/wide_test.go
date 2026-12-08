package monitor

import (
	"encoding/json"
	"math"
	"otto/internal/chronotime"
	"strings"
	"sync"
	"testing"
)

func wideSample(metric string, value float64, labels ...string) Sample {
	m := map[string]string{}
	for i := 0; i < len(labels); i += 2 {
		m[labels[i]] = labels[i+1]
	}
	return Sample{Metric: metric, Value: value, Labels: m}
}
func widePod() PodSnap {
	p := DefaultPodSnap()
	p.Namespace = "shop"
	p.Name = "web-a"
	p.Workload = "web"
	return p
}
func TestSourceCounterIncrementsSeedAndRetention(t *testing.T) {
	var c Counters
	for i, tc := range []struct{ v, w float64 }{{100, 0}, {130, 30}, {7, 7}, {7, 0}} {
		if got := c.Increment("k", tc.v); got != tc.w {
			t.Fatalf("step%d got%v", i, got)
		}
	}
	c.Seed("k", 1)
	if got := c.Increment("k", 9); got != 2 {
		t.Fatal(got)
	}
	c.Seed(SeriesKey("shop", "web-a", "http_requests_total", map[string]string{"z": "x", "a": "b"}), 4)
	if got := SeriesKey("shop", "web-a", "m", map[string]string{"z": "x", "a": "b"}); got != "shop/web-a\x1fm\x1fa=b\x1fz=x" {
		t.Fatal(got)
	}
	c.RetainPods(map[string]bool{"shop/web-a": true})
	if c.Len() != 1 || c.IsEmpty() {
		t.Fatal(c.Len())
	}
	c.RetainPods(nil)
	if !c.IsEmpty() {
		t.Fatal(c.Len())
	}
}
func TestSourceWidePodRowsAndWholeSecondJSON(t *testing.T) {
	p := widePod()
	var c Counters
	cycle := func(n float64) []Sample {
		return []Sample{
			wideSample("mem_working_set_bytes", 100), wideSample("mem_working_set_bytes", 50), wideSample("mem_sys_bytes", 999),
			wideSample("http_requests_total", 10*n, "code", "200"), wideSample("http_requests_total", n, "status", "503"),
			wideSample("http_request_duration_seconds_bucket", 4*n, "le", "0.1"), wideSample("http_request_duration_seconds_bucket", 11*n, "le", "+Inf"),
			wideSample("http_request_duration_seconds_sum", .5*n), wideSample("http_request_duration_seconds_count", 11*n), wideSample("restarts_total", 3)}
	}
	first := FoldPodRow(&c, p, cycle(1))
	if first.Mem != 150 || !first.HasMem || first.Req != 0 || first.Err != 0 || !first.HasCounters {
		t.Fatal(first)
	}
	second := FoldPodRow(&c, p, cycle(3))
	if second.Req != 22 || second.Err != 2 || second.LatSum != 1 || second.LatCnt != 22 || second.Hist["0.1"] != 8 || second.Hist["+Inf"] != 22 {
		t.Fatal(second)
	}
	at, e := chronotime.ParseRFC3339("2016-12-31T23:59:60.123Z")
	if e != nil {
		t.Fatal(e)
	}
	line := RowNDJSON("c<1", at, p, second)
	var v map[string]any
	if e = json.Unmarshal([]byte(line), &v); e != nil {
		t.Fatal(e)
	}
	if v["ts"] != "2016-12-31T23:59:60Z" || v["has_mem"] != float64(1) || !strings.HasSuffix(line, "\n") || !strings.Contains(line, `"cluster_id":"c<1"`) {
		t.Fatal(line)
	}
	r := FoldPodRow(&c, p, []Sample{wideSample("jvm_memory_used_bytes", 10, "area", "heap"), wideSample("jvm_memory_used_bytes", 5, "area", "nonheap")})
	if r.Mem != 15 {
		t.Fatal(r)
	}
	r = FoldPodRow(&c, p, []Sample{wideSample("jvm_memory_used_bytes", 10), wideSample("mem_sys_bytes", 7)})
	if r.Mem != 7 {
		t.Fatal(r)
	}
	r = FoldPodRow(&c, p, []Sample{wideSample("http_requests_total", math.NaN()), wideSample("http_requests_total", math.Inf(1)), wideSample("mem_sys_bytes", math.Inf(1))})
	if r.HasCounters || !r.HasMem {
		t.Fatal(r)
	}
	if !strings.Contains(RowNDJSON("c", at, p, r), `"mem":null`) {
		t.Fatal(r)
	}
	if CodeOf(map[string]string{"code": "", "status": "502", "status_code": "200"}) != "502" {
		t.Fatal("status priority")
	}
}
func TestSourceWideCycleKeepsFailedScrapeAndDropsVanished(t *testing.T) {
	state := NewCounterState()
	p := widePod()
	other := p
	other.Name = "web-b"
	pods := snaps(p, other)
	key := SnapKey(p.Namespace, p.Name)
	at := classifyNow(t)
	samples := map[string][]Sample{key: {wideSample("http_requests_total", 5, "code", "200")}}
	if nd := state.CycleNDJSON("c", at, pods, samples); strings.Count(nd, "\n") != 1 {
		t.Fatal(nd)
	}
	state.CycleNDJSON("c", at, pods, nil)
	samples[key][0].Value = 9
	var v map[string]any
	json.Unmarshal([]byte(state.CycleNDJSON("c", at, pods, samples)), &v)
	if v["req"] != float64(4) {
		t.Fatal(v)
	}
	delete(pods, key)
	state.CycleNDJSON("c", at, pods, samples)
	state.WithCounters("c", func(c *Counters) {
		if c.Len() != 0 {
			t.Fatal(c.Len())
		}
	})
	// Concurrent loop/run-now callers share one cluster map; other clusters are isolated.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			state.WithCounters("other", func(c *Counters) { c.Increment("k", 10); c.Seeded = true })
		}()
	}
	wg.Wait()
	state.WithCounters("other", func(c *Counters) {
		if c.Len() != 1 || !c.Seeded {
			t.Fatal(c)
		}
	})
}
func TestSourceWideSeedingQueryAndTypedRows(t *testing.T) {
	q := SeedSQL("c'1\\\n")
	if !strings.Contains(q, `cluster_id = 'c\'1\\\n'`) || !strings.Contains(q, "'http_requests_total'") || strings.Contains(q, "mem_") || !strings.Contains(q, "FROM k8s_latest") {
		t.Fatal(q)
	}
	var c Counters
	SeedFromRows(&c, []any{map[string]any{"namespace": "shop", "pod": "web-a", "metric": "http_requests_total", "labels": map[string]any{"code": "200"}, "v": json.Number("40")}, map[string]any{"namespace": "shop", "pod": "web-a", "metric": "http_requests_total", "labels": map[string]any{"code": "200"}, "v": "100"}, map[string]any{"v": " 10"}, map[string]any{"labels": map[string]any{"x": 42}, "v": "3"}})
	r := FoldPodRow(&c, widePod(), []Sample{wideSample("http_requests_total", 45, "code", "200")})
	if r.Req != 5 || c.Len() != 2 {
		t.Fatal(r, c.Len())
	}
	if c.Increment(SeriesKey("", "", "", map[string]string{"x": ""}), 4) != 1 {
		t.Fatal("nonstring label not empty")
	}
}
