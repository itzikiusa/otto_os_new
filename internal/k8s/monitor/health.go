package monitor

// Source: monitor/health.rs typed workload statistics and pure digest helpers.
import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
	"sort"
)

const MemPctThreshold = 85.0
const MemTrendPctThreshold = 25.0
const ErrMultiplier = 3.0
const ErrMinPct = 1.0
const P95Multiplier = 3.0
const HealthListCap = 20
const latestSeconds int64 = 900

type RestartCounts struct {
	OOM     uint32 `json:"oom"`
	Crash   uint32 `json:"crash"`
	Probe   uint32 `json:"probe"`
	Unknown uint32 `json:"unknown"`
}

func (r RestartCounts) Total() uint32 { return r.OOM + r.Crash + r.Probe + r.Unknown }
func (r *RestartCounts) bump(class string, n uint32) {
	switch class {
	case "oom":
		r.OOM += n
	case "crash":
		r.Crash += n
	case "probe":
		r.Probe += n
	default:
		r.Unknown += n
	}
}

type PodStat struct {
	Pod              string        `json:"pod"`
	Node             string        `json:"node"`
	Phase            string        `json:"phase"`
	Ready            bool          `json:"ready"`
	Version          string        `json:"version"`
	MemBytes         float64       `json:"mem_bytes"`
	MemLimit         float64       `json:"mem_limit"`
	MemPct           float64       `json:"mem_pct"`
	RestartsLifetime int64         `json:"restarts_lifetime"`
	Restarts         RestartCounts `json:"restarts"`
	Crashloop        bool          `json:"crashloop"`
	AgeSeconds       int64         `json:"age_seconds"`
}
type WorkloadStat struct {
	Namespace         string        `json:"namespace"`
	Workload          string        `json:"workload"`
	Kind              string        `json:"kind"`
	Pods              uint32        `json:"pods"`
	Ready             uint32        `json:"ready"`
	MemBytes          float64       `json:"mem_bytes"`
	MemLimit          float64       `json:"mem_limit"`
	MemPct            float64       `json:"mem_pct"`
	MemAvg            float64       `json:"mem_avg"`
	MemMax            float64       `json:"mem_max"`
	MemMaxPod         string        `json:"mem_max_pod"`
	MemSampled        uint32        `json:"mem_sampled"`
	PodsDetail        []PodStat     `json:"pods_detail"`
	MemTrendPct       *float64      `json:"mem_trend_pct"`
	Restarts          RestartCounts `json:"restarts"`
	ChurnPlanned      uint32        `json:"churn_planned"`
	ChurnUnknown      uint32        `json:"churn_unknown"`
	RPS               float64       `json:"rps"`
	ErrPct            float64       `json:"err_pct"`
	ErrPctBaseline    float64       `json:"err_pct_baseline"`
	RPSBaseline       float64       `json:"rps_baseline"`
	LatencyKind       string        `json:"latency_kind"`
	LatencyMS         float64       `json:"latency_ms"`
	LatencyBaselineMS float64       `json:"latency_baseline_ms"`
	Versions          []string      `json:"versions"`
	Crashloop         uint32        `json:"crashloop"`
}

func DefaultWorkloadStat() WorkloadStat {
	return WorkloadStat{PodsDetail: []PodStat{}, Versions: []string{}}
}

type healthFloat64 float64

func (v healthFloat64) MarshalJSON() ([]byte, error) {
	return serdejson.MarshalFloat64(float64(v)), nil
}
func (p PodStat) MarshalJSON() ([]byte, error) {
	type alias PodStat
	return json.Marshal(struct {
		alias
		MemBytes healthFloat64 `json:"mem_bytes"`
		MemLimit healthFloat64 `json:"mem_limit"`
		MemPct   healthFloat64 `json:"mem_pct"`
	}{alias(p), healthFloat64(p.MemBytes), healthFloat64(p.MemLimit), healthFloat64(p.MemPct)})
}
func (s WorkloadStat) MarshalJSON() ([]byte, error) {
	if s.PodsDetail == nil {
		s.PodsDetail = []PodStat{}
	}
	if s.Versions == nil {
		s.Versions = []string{}
	}
	var trend *healthFloat64
	if s.MemTrendPct != nil {
		v := healthFloat64(*s.MemTrendPct)
		trend = &v
	}
	type alias WorkloadStat
	return json.Marshal(struct {
		alias
		MemBytes          healthFloat64  `json:"mem_bytes"`
		MemLimit          healthFloat64  `json:"mem_limit"`
		MemPct            healthFloat64  `json:"mem_pct"`
		MemAvg            healthFloat64  `json:"mem_avg"`
		MemMax            healthFloat64  `json:"mem_max"`
		MemTrendPct       *healthFloat64 `json:"mem_trend_pct"`
		RPS               healthFloat64  `json:"rps"`
		ErrPct            healthFloat64  `json:"err_pct"`
		ErrPctBaseline    healthFloat64  `json:"err_pct_baseline"`
		RPSBaseline       healthFloat64  `json:"rps_baseline"`
		LatencyMS         healthFloat64  `json:"latency_ms"`
		LatencyBaselineMS healthFloat64  `json:"latency_baseline_ms"`
	}{alias(s), healthFloat64(s.MemBytes), healthFloat64(s.MemLimit), healthFloat64(s.MemPct), healthFloat64(s.MemAvg), healthFloat64(s.MemMax), trend, healthFloat64(s.RPS), healthFloat64(s.ErrPct), healthFloat64(s.ErrPctBaseline), healthFloat64(s.RPSBaseline), healthFloat64(s.LatencyMS), healthFloat64(s.LatencyBaselineMS)})
}
func healthKey(ns, wl string) string { return ns + "/" + wl }
func seedWorkloadStats(snapshot Snapshot, ns *string, now func() chronotime.Time) map[string]*WorkloadStat {
	out := map[string]*WorkloadStat{}
	for _, key := range sortedKeys(snapshot) {
		p := snapshot[key]
		if ns != nil && *ns != "" && p.Namespace != *ns {
			continue
		}
		k := healthKey(p.Namespace, p.Workload)
		s := out[k]
		if s == nil {
			v := DefaultWorkloadStat()
			v.Namespace = p.Namespace
			v.Workload = p.Workload
			v.Kind = p.WorkloadKind
			s = &v
			out[k] = s
		}
		s.Pods++
		if p.Ready {
			s.Ready++
		}
		s.MemLimit += float64(p.MemLimit)
		crashloop := false
		var restarts int64
		for _, c := range p.Containers {
			if c.WaitingReason == "CrashLoopBackOff" {
				crashloop = true
			}
			restarts += c.Restarts
		}
		if crashloop {
			s.Crashloop++
		}
		var age int64
		if created, e := chronotime.ParseRFC3339(p.Created); e == nil {
			age = max(now().Sub(created).NumSeconds(), 0)
		}
		s.PodsDetail = append(s.PodsDetail, PodStat{Pod: p.Name, Node: p.Node, Phase: p.Phase, Ready: p.Ready, Version: p.Version, MemLimit: float64(p.MemLimit), RestartsLifetime: restarts, Crashloop: crashloop, AgeSeconds: age})
	}
	for _, s := range out {
		sort.SliceStable(s.PodsDetail, func(i, j int) bool { return s.PodsDetail[i].Pod < s.PodsDetail[j].Pod })
		for _, p := range s.PodsDetail {
			if p.Version != "" && !contains(s.Versions, p.Version) {
				s.Versions = append(s.Versions, p.Version)
			}
		}
	}
	return out
}
func Outliers(stats []WorkloadStat) ([]any, []any, []any) {
	type scored struct {
		score float64
		value any
	}
	mem, err, lat := []scored{}, []scored{}, []scored{}
	for _, s := range stats {
		trend := 0.0
		var trendLabel any
		if s.MemTrendPct != nil {
			trend = *s.MemTrendPct
			trendLabel = fmt.Sprintf("%+.0f%%", trend)
		}
		if s.MemLimit > 0 && s.MemPct >= MemPctThreshold || s.MemTrendPct != nil && trend >= MemTrendPctThreshold && s.MemBytes > 0 {
			limit := "none"
			if s.MemLimit > 0 {
				limit = HumanBytes(s.MemLimit)
			}
			mem = append(mem, scored{sourceF64Max(s.MemPct, trend), map[string]any{"namespace": s.Namespace, "workload": s.Workload, "mem": HumanBytes(s.MemBytes), "limit": limit, "pct": round1(s.MemPct), "trend": trendLabel}})
		}
		if s.RPS > 0 && s.ErrPct >= ErrMinPct && s.ErrPct >= ErrMultiplier*sourceF64Max(s.ErrPctBaseline, .1) {
			err = append(err, scored{s.ErrPct, map[string]any{"namespace": s.Namespace, "workload": s.Workload, "err_pct": round1(s.ErrPct), "baseline_pct": round1(s.ErrPctBaseline), "rps": round1(s.RPS)}})
		}
		if s.LatencyMS > 0 && s.LatencyBaselineMS > 0 && s.LatencyMS >= P95Multiplier*s.LatencyBaselineMS {
			lat = append(lat, scored{s.LatencyMS, map[string]any{"namespace": s.Namespace, "workload": s.Workload, "kind": s.LatencyKind, "ms": round1(s.LatencyMS), "baseline_ms": round1(s.LatencyBaselineMS)}})
		}
	}
	take := func(list []scored) []any {
		sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
		out := make([]any, 0, min(len(list), HealthListCap))
		for _, v := range list[:min(len(list), HealthListCap)] {
			out = append(out, v.value)
		}
		return out
	}
	return take(mem), take(err), take(lat)
}
func round1(v float64) float64 { return math.Round(v*10) / 10 }
func HumanBytes(b float64) string {
	// Rust's fixed Display formatter uses lowercase inf without an implicit +.
	if math.IsInf(b, 1) {
		return "infTiB"
	}
	if math.IsInf(b, -1) {
		return "-infB"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	i := 0
	for b >= 1024 && i < len(units)-1 {
		b /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f%s", b, units[i])
	}
	return fmt.Sprintf("%.1f%s", b, units[i])
}
func PodCounts(snapshot Snapshot) map[string]int {
	counts := map[string]int{"running": 0, "pending": 0, "failed": 0, "succeeded": 0, "crashloop": 0, "total": len(snapshot)}
	for _, p := range snapshot {
		switch p.Phase {
		case "Running":
			counts["running"]++
		case "Pending":
			counts["pending"]++
		case "Failed":
			counts["failed"]++
		case "Succeeded":
			counts["succeeded"]++
		}
		for _, c := range p.Containers {
			if c.WaitingReason == "CrashLoopBackOff" {
				counts["crashloop"]++
				break
			}
		}
	}
	return counts
}
