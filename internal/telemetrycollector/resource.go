package telemetrycollector

import (
	"context"
	"math"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	usageSampler "otto/internal/usage/sampler"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

func sanitizeProfile(text string) []string {
	frames := []string{}
	trim := func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("+|!:", r) }
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "Binary Images:") {
			break
		}
		prefixRunes := []rune{}
		for _, r := range line {
			if !trim(r) || len(prefixRunes) == 64 {
				break
			}
			prefixRunes = append(prefixRunes, r)
		}
		rest := strings.TrimLeftFunc(line, trim)
		count, symbol, ok := strings.Cut(rest, " ")
		if !ok {
			continue
		}
		if _, err := strconv.ParseUint(count, 10, 64); err != nil {
			continue
		}
		symbol = strings.TrimSpace(symbol)
		symbol, _, _ = strings.Cut(symbol, " (in ")
		symbol = strings.TrimSpace(symbol)
		if symbol == "" || len(symbol) > 200 || strings.Contains(symbol, "/") || strings.Contains(symbol, "0x") || strings.ContainsAny(symbol, "[\"") {
			continue
		}
		valid := true
		for _, r := range symbol {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("_:<>~*&.,() -+", r)) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		frames = append(frames, string(prefixRunes)+count+" "+symbol)
		if len(frames) == 2000 {
			break
		}
	}
	return frames
}

type spikeDetector struct {
	previous map[string]telemetry.ResourcePoint
	high     map[string]uint32
	last     map[string]int64
}

func newSpikeDetector() *spikeDetector {
	return &spikeDetector{map[string]telemetry.ResourcePoint{}, map[string]uint32{}, map[string]int64{}}
}
func (d *spikeDetector) observe(p telemetry.ResourcePoint, c telemetry.Config) bool {
	if p.CPUPercent != nil && *p.CPUPercent >= c.CPUSpikePercent {
		if d.high[p.Process] != math.MaxUint32 {
			d.high[p.Process]++
		}
	} else {
		d.high[p.Process] = 0
	}
	old, has := d.previous[p.Process]
	jump := has && old.RSSMB != nil && p.RSSMB != nil && *p.RSSMB-*old.RSSMB >= c.RSSSpikeMB
	last, seen := d.last[p.Process]
	spike := (d.high[p.Process] >= 2 || jump) && (!seen || p.Timestamp-last >= 60)
	p.CPUPercent = clonePointer(p.CPUPercent)
	p.RSSMB = clonePointer(p.RSSMB)
	p.HostLoad = clonePointer(p.HostLoad)
	d.previous[p.Process] = p
	if spike {
		d.last[p.Process] = p.Timestamp
	}
	return spike
}

type resourceTarget struct {
	label    string
	identity processidentity.Basic
}
type rawResources interface {
	Snapshot(context.Context, processidentity.Basic) (usageSampler.ProcessResourceSnapshot, bool, error)
	ResourceCoalition(context.Context, processidentity.Basic) (uint64, bool, error)
	LoadAverage(context.Context) (float64, error)
}
type processKey struct {
	pid   processidentity.PID
	birth processidentity.Birth
}
type cpuHistory struct {
	snapshot           usageSampler.ProcessResourceSnapshot
	oldUser, oldSystem uint64
	cpu                float32
}
type resourceIdentityReader interface {
	InspectBasic(context.Context, processidentity.PID) (*processidentity.Basic, error)
}
type resourceSampler struct {
	identity resourceIdentityReader
	mu       sync.Mutex
	raw      rawResources
	history  map[processKey]cpuHistory
}

func newResourceSampler(raw rawResources) *resourceSampler {
	return &resourceSampler{raw: raw, history: map[processKey]cpuHistory{}}
}
func (s *resourceSampler) reset() {
	s.mu.Lock()
	s.history = map[processKey]cpuHistory{}
	s.mu.Unlock()
}
func satSum(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}
func satDiff(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

// source sysinfo0.39.6 Apple ClockInfo::get_time_interval. These are the same
// raw native units/formulas as usage/sampler; no per-PID blocking Sample sleep.
func resourceInterval(old, next usageSampler.Clock) float64 {
	count := min(len(old.CPUs), len(next.CPUs))
	var ticks uint32
	for i := 0; i < count; i++ {
		a := [4]uint32{uint32(old.CPUs[i].User), uint32(old.CPUs[i].System), uint32(old.CPUs[i].Idle), uint32(old.CPUs[i].Nice)}
		b := [4]uint32{uint32(next.CPUs[i].User), uint32(next.CPUs[i].System), uint32(next.CPUs[i].Idle), uint32(next.CPUs[i].Nice)}
		for k := range a {
			if b[k] > a[k] {
				ticks += b[k] - a[k]
			}
		}
	}
	base := float64(ticks) / float64(count) * (1e9 / next.TicksPerSecond)
	if base < 2e8 {
		return 2e8
	}
	return base / (float64(next.TimebaseNumer) / float64(next.TimebaseDenom))
}
func processCPU(old cpuHistory, next usageSampler.ProcessResourceSnapshot) cpuHistory {
	result := old
	p := next.Process
	if next.ClockValid && old.snapshot.ClockValid {
		interval := resourceInterval(old.snapshot.Clock, next.Clock)
		previous := satSum(old.oldUser, old.oldSystem)
		if interval > 0.000001 && previous > 0 {
			delta := satDiff(satSum(p.TotalUser, p.TotalSystem), previous)
			if delta > 0 {
				result.cpu = float32(float64(delta) / interval * 100)
			}
		}
		result.oldUser = p.TotalUser
		result.oldSystem = p.TotalSystem
	} else {
		total := satSum(satSum(satSum(p.ThreadUser, p.ThreadSystem), p.TotalUser), p.TotalSystem)
		delta := satDiff(total, old.oldUser)
		if total < old.oldUser {
			delta = total
		}
		elapsed := satDiff(p.AbsoluteTime, old.oldSystem)
		if p.AbsoluteTime < old.oldSystem {
			elapsed = p.AbsoluteTime
		}
		result.oldUser = total
		result.oldSystem = p.AbsoluteTime
		if elapsed == 0 {
			result.cpu = 0
		} else {
			result.cpu = float32(float64(delta) * 100 / float64(elapsed))
		}
	}
	result.snapshot = next
	return result
}
func (s *resourceSampler) sampleTargets(ctx context.Context, targets []resourceTarget, at time.Time) ([]telemetry.ResourcePoint, error) {
	return s.sampleTargetsWithDesktopContext(ctx, targets, at, nil)
}
func (s *resourceSampler) sampleTargetsWithDesktopContext(ctx context.Context, targets []resourceTarget, at time.Time, desktopContext context.Context) ([]telemetry.ResourcePoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	grouped := map[string]telemetry.ResourcePoint{}
	seen := map[processKey]cpuHistory{}
	for _, target := range targets {
		targetContext := ctx
		if desktopContext != nil && desktopResourceLabel(target.label) {
			targetContext = desktopContext
		}
		if targetContext.Err() != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		next, present, err := s.raw.Snapshot(targetContext, target.identity)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if targetContext.Err() != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if !present || next.Identity.PID != target.identity.PID || next.Identity.Birth != target.identity.Birth {
			continue
		}
		key := processKey{target.identity.PID, target.identity.Birth}
		old, previous := s.history[key]
		if !previous {
			old = cpuHistory{snapshot: next, oldUser: next.Process.TotalUser, oldSystem: next.Process.TotalSystem}
			if !next.ClockValid {
				old.oldUser = satSum(satSum(satSum(next.Process.TotalUser, next.Process.TotalSystem), next.Process.ThreadUser), next.Process.ThreadSystem)
				old.oldSystem = next.Process.AbsoluteTime
			}
		}
		updated := processCPU(old, next)
		seen[key] = updated
		point, exists := grouped[target.label]
		if !exists {
			point = telemetry.ResourcePoint{Timestamp: at.Unix(), Process: target.label}
		}
		if previous {
			value := float64(updated.cpu)
			if point.CPUPercent != nil {
				value += *point.CPUPercent
			}
			point.CPUPercent = &value
		}
		rss := float64(next.Process.ResidentBytes) / 1048576
		if point.RSSMB != nil {
			rss += *point.RSSMB
		}
		point.RSSMB = &rss
		grouped[target.label] = point
	}
	s.history = seen
	labels := make([]string, 0, len(grouped))
	for k := range grouped {
		labels = append(labels, k)
	}
	sort.Strings(labels)
	out := make([]telemetry.ResourcePoint, 0, len(labels)+1)
	for _, label := range labels {
		out = append(out, grouped[label])
	}
	host := telemetry.ResourcePoint{Timestamp: at.Unix(), Process: "host"}
	if load, err := s.raw.LoadAverage(ctx); err == nil {
		host.HostLoad = &load
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out = append(out, host)
	return out, nil
}
