package monitor

import (
	"encoding/json"
	"math"
	"otto/internal/chronotime"
	"strings"
	"testing"
)

func healthStat(wl string) WorkloadStat {
	s := DefaultWorkloadStat()
	s.Namespace = "ns"
	s.Workload = wl
	s.Kind = "deployment"
	s.Pods = 1
	s.Ready = 1
	return s
}
func TestSourceMonitorHealthOutlierThresholds(t *testing.T) {
	mem := healthStat("gofinancial")
	mem.MemBytes = 1.9 * 1073741824
	mem.MemLimit = 2 * 1073741824
	mem.MemPct = 95
	err := healthStat("onlineplayer")
	err.RPS = 42
	err.ErrPct = 4.1
	err.ErrPctBaseline = .3
	lat := healthStat("slow")
	lat.LatencyKind = "p95"
	lat.LatencyMS = 1800
	lat.LatencyBaselineMS = 220
	fine := healthStat("fine")
	fine.MemBytes = 100
	fine.MemLimit = 1000
	fine.MemPct = 10
	fine.RPS = 10
	fine.ErrPct = .5
	fine.ErrPctBaseline = .4
	m, e, l := Outliers([]WorkloadStat{mem, err, lat, fine})
	if len(m) != 1 || len(e) != 1 || len(l) != 1 {
		t.Fatal(m, e, l)
	}
	if m[0].(map[string]any)["workload"] != "gofinancial" || m[0].(map[string]any)["limit"] != "2.0GiB" || e[0].(map[string]any)["workload"] != "onlineplayer" || l[0].(map[string]any)["workload"] != "slow" {
		t.Fatal(m, e, l)
	}
	leaky := healthStat("leaky")
	leaky.MemBytes = 500
	trend := 40.0
	leaky.MemTrendPct = &trend
	m, _, _ = Outliers([]WorkloadStat{leaky})
	if len(m) != 1 || m[0].(map[string]any)["trend"] != "+40%" || m[0].(map[string]any)["limit"] != "none" {
		t.Fatal(m)
	}
	tiny := healthStat("tiny")
	tiny.RPS = 5
	tiny.ErrPct = .6
	tiny.ErrPctBaseline = .1
	_, e, _ = Outliers([]WorkloadStat{tiny})
	if len(e) != 0 {
		t.Fatal(e)
	}
	// Equal thresholds include the outlier; all lists are capped after stable descending sort.
	all := []WorkloadStat{}
	for i := 0; i < 25; i++ {
		s := healthStat("same")
		s.MemBytes = 1
		s.MemLimit = 1
		s.MemPct = MemPctThreshold + float64(i)
		all = append(all, s)
	}
	m, _, _ = Outliers(all)
	if len(m) != 20 || m[0].(map[string]any)["pct"] != float64(109) {
		t.Fatal(m)
	}
}
func TestSourceMonitorHealthHumanBytesAndSnapshotSeed(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want string
	}{{512, "512B"}, {27 * 1048576, "27.0MiB"}, {1.5 * 1073741824, "1.5GiB"}, {1e30, "909494701772928256.0TiB"}} {
		if got := HumanBytes(tc.v); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	a := snap("a-1", "a-abcdef", 2, "", 0)
	a.Workload = "a"
	a.MemLimit = 100
	a.Created = "2030-01-02T11:59:00Z"
	a.Version = "1.0"
	b := a
	b.Name = "a-2"
	b.Ready = false
	b.Version = "1.1"
	b.Containers = map[string]ContainerSnap{"c": {WaitingReason: "CrashLoopBackOff", Restarts: 3}}
	now := classifyNow(t)
	seed := seedWorkloadStats(snaps(b, a), nil, func() chronotime.Time { return now })
	s := seed["ns/a"]
	if s == nil || s.Pods != 2 || s.Ready != 1 || s.Crashloop != 1 || s.MemLimit != 200 || len(s.Versions) != 2 || s.Versions[0] != "1.0" || s.Versions[1] != "1.1" || s.PodsDetail[0].AgeSeconds != 60 || s.PodsDetail[1].RestartsLifetime != 3 {
		t.Fatal(s)
	}
	ns := "other"
	if len(seedWorkloadStats(snaps(a, b), &ns, func() chronotime.Time { return now })) != 0 {
		t.Fatal("namespace")
	}
	counts := PodCounts(snaps(a, b))
	if counts["running"] != 2 || counts["crashloop"] != 1 || counts["total"] != 2 {
		t.Fatal(counts)
	}
	var r RestartCounts
	r.bump("oom", 1)
	r.bump("crash", 2)
	r.bump("probe", 3)
	r.bump("future", 4)
	if r.Total() != 10 {
		t.Fatal(r)
	}
}
func TestSourceMonitorHealthTypedJSONDefaultsAndNonfinite(t *testing.T) {
	s := DefaultWorkloadStat()
	s.MemBytes = math.Inf(1)
	s.RPS = 1
	s.PodsDetail = []PodStat{{MemBytes: math.NaN()}}
	raw, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(raw), `"mem_bytes":null`) || !strings.Contains(string(raw), `"rps":1.0`) || !strings.Contains(string(raw), `"versions":[]`) {
		t.Fatal(string(raw))
	}
	var v map[string]any
	if e = json.Unmarshal(raw, &v); e != nil {
		t.Fatal(e)
	}
	if v["mem_trend_pct"] != nil || v["pods_detail"] == nil {
		t.Fatal(v)
	}
}

func TestSourceMonitorHealthHumanBytesNonfinite(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want string
	}{{math.Inf(1), "infTiB"}, {math.Inf(-1), "-infB"}, {math.NaN(), "NaNB"}} {
		if got := HumanBytes(tc.v); got != tc.want {
			t.Errorf("%v =>%s want%s", tc.v, got, tc.want)
		}
	}
}
