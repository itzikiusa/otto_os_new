package telemetrycollector

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	usageSampler "otto/internal/usage/sampler"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceProfileRedactsPathsAddressesAndHeaders(t *testing.T) {
	frames := sanitizeProfile("Process: ottod [123]\nPath: /Users/private/otto\n    + 9 tokio::runtime::park (in ottod) + 10 [0xABC]\nBinary Images:\n /private/secrets")
	if len(frames) != 1 || frames[0] != "    + 9 tokio::runtime::park" {
		t.Fatal(frames)
	}
	weighted := sanitizeProfile("100 hot (in ottod)\n  + 1 cold (in ottod)\n1 hot (in ottod)")
	if len(weighted) != 3 || weighted[0] != "100 hot" || weighted[1] != "  + 1 cold" || weighted[2] != "1 hot" {
		t.Fatal(weighted)
	}
}
func TestSourceSpikesRequireSustainedCPUOrAbruptMemory(t *testing.T) {
	detector := newSpikeDetector()
	cfg := telemetry.DefaultConfig()
	cpu, rss := 90.0, 100.0
	point := telemetry.ResourcePoint{Timestamp: 100, Process: "daemon", CPUPercent: &cpu, RSSMB: &rss}
	if detector.observe(point, cfg) {
		t.Fatal("first high CPU")
	}
	point.Timestamp = 105
	if !detector.observe(point, cfg) {
		t.Fatal("sustained CPU missed")
	}
	point.Timestamp = 110
	if detector.observe(point, cfg) {
		t.Fatal("cooldown missing")
	}
	point.Timestamp = 200
	cpu = 0
	rss = 400
	if !detector.observe(point, cfg) {
		t.Fatal("memory jump missed")
	}
}
func TestTraceUsesExactStoredTypesAndValidatesBeforeIO(t *testing.T) {
	var traces atomic.Int32
	e, _ := privateUsageEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 && string(raw[:min(len(raw), 14)]) == "SELECT TraceId" {
			traces.Add(1)
			io.WriteString(w, `{"TraceId":"11111111111111111111111111111111","SpanId":"2222222222222222","ParentSpanId":"","SpanName":"op [cancelled] [cancelled]","SpanKind":"SPAN_KIND_SERVER","SpanAttributes":{"otto.component":"daemon","otto.status":"cancelled","otto.items":18446744073709551615},"StatusCode":"Error","started":"18446744073709551615","Duration":"250000000"}`+"\n")
		}
	}), nil)
	s, err := New(e, t.TempDir(), telemetry.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if _, err = s.Trace(context.Background(), "'; SELECT"); err == nil || err.Error() != "invalid trace ID" || traces.Load() != 0 {
		t.Fatal(err, traces.Load())
	}
	got, err := s.Trace(context.Background(), "11111111111111111111111111111111")
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	if got[0].StartUnixNano != ^uint64(0) || got[0].DurationMS != 250 || got[0].Name != "op" || got[0].Kind != "span_kind_server" || got[0].ParentSpanID != nil || got[0].Status != "cancelled" || got[0].Component != "daemon" {
		t.Fatal(got[0])
	}
	if len(got[0].Attributes) != 1 || got[0].Attributes["otto.items"] != json.Number("18446744073709551615") {
		t.Fatal(got[0].Attributes)
	}
}

type rawResourceFixture struct {
	snapshots map[processidentity.PID]usageSampler.ProcessResourceSnapshot
	load      float64
}

func (f *rawResourceFixture) Snapshot(_ context.Context, b processidentity.Basic) (usageSampler.ProcessResourceSnapshot, bool, error) {
	v, ok := f.snapshots[b.PID]
	return v, ok, nil
}
func (f *rawResourceFixture) ResourceCoalition(context.Context, processidentity.Basic) (uint64, bool, error) {
	return 0, false, nil
}
func (f *rawResourceFixture) LoadAverage(context.Context) (float64, error) { return f.load, nil }
func TestResourceSamplerAbsentFirstCPUThenActualRawDeltaAndPIDReuse(t *testing.T) {
	uid := uint32(42)
	exe := "/private/owned/daemon"
	identity := processidentity.Basic{PID: 7, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 100, Fraction: 2}}
	raw := &rawResourceFixture{load: 2.5, snapshots: map[processidentity.PID]usageSampler.ProcessResourceSnapshot{7: {Identity: identity, Process: usageSampler.Process{Present: true, ResidentBytes: 1048576, TotalUser: 100000000}, Clock: usageSampler.Clock{TicksPerSecond: 100, TimebaseNumer: 1, TimebaseDenom: 1, CPUs: []usageSampler.CPUTicks{{User: 100}}}, ClockValid: true, ObservedAt: time.Unix(1, 0)}}}
	sampler := newResourceSampler(raw)
	got, err := sampler.sampleTargets(context.Background(), []resourceTarget{{"daemon", identity}}, time.Unix(10, 0))
	if err != nil || len(got) != 2 || got[0].CPUPercent != nil || got[0].RSSMB == nil || *got[0].RSSMB != 1 || got[1].HostLoad == nil || *got[1].HostLoad != 2.5 {
		t.Fatal(got, err)
	}
	next := raw.snapshots[7]
	next.Process.TotalUser += 500000000
	next.Clock.CPUs = []usageSampler.CPUTicks{{User: 200}}
	next.ObservedAt = time.Unix(2, 0)
	raw.snapshots[7] = next
	got, err = sampler.sampleTargets(context.Background(), []resourceTarget{{"daemon", identity}}, time.Unix(11, 0))
	if err != nil || got[0].CPUPercent == nil || *got[0].CPUPercent != 50 {
		t.Fatal(got, err)
	}
	identity.Birth.Fraction++
	next.Identity = identity
	raw.snapshots[7] = next
	got, err = sampler.sampleTargets(context.Background(), []resourceTarget{{"daemon", identity}}, time.Unix(12, 0))
	if err != nil || got[0].CPUPercent != nil {
		t.Fatal("PID reuse retained CPU", got, err)
	}
}
