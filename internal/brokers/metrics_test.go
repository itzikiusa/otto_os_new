package brokers

import (
	"math"
	"otto/internal/chronotime"
	"testing"
	"time"
)

func metricClock(ms int64) func() chronotime.Time {
	return func() chronotime.Time { t, _ := chronotime.FromUnix(ms/1000, uint32(ms%1000)*1000000); return t }
}
func TestSourceParseBasicExposition(t *testing.T) {
	s := ParsePrometheus("# HELP x\n# TYPE x counter\nredpanda_memory_allocated_memory{shard=\"0\"} 1048576\nredpanda_memory_allocated_memory{shard=\"1\"} 2097152\nredpanda_memory_available_memory{shard=\"0\"} 1000\nredpanda_cpu_busy_seconds_total{shard=\"0\"} 5.0\nredpanda_cpu_busy_seconds_total{shard=\"1\"} 3.0\n")
	if len(s) != 5 {
		t.Fatal(s)
	}
	sum := 0.0
	for _, v := range s {
		if v.Name == "redpanda_memory_allocated_memory" {
			sum += v.Value
		}
	}
	if sum != 3145728 {
		t.Fatal(sum)
	}
}
func TestSourceBuildMetricsAndCPURate(t *testing.T) {
	s := ClusterMetricState{now: metricClock(1000)}
	text := "redpanda_cpu_busy_seconds_total{shard=\"0\"} 0\nredpanda_memory_allocated_memory{shard=\"0\"} 1000\nredpanda_memory_available_memory{shard=\"0\"} 3000\n"
	m := s.Build(0, &text)
	if !m.PrometheusAvailable || len(m.Brokers) != 1 || m.Brokers[0].MemoryUsedBytes == nil || *m.Brokers[0].MemoryUsedBytes != 1000 || m.Brokers[0].MemoryTotalBytes == nil || *m.Brokers[0].MemoryTotalBytes != 4000 || m.Brokers[0].CPUPercent != nil {
		t.Fatal(m)
	}
	s.now = metricClock(2000)
	text = "redpanda_cpu_busy_seconds_total{shard=\"0\"} 0.5\n"
	m = s.Build(100, &text)
	if m.Brokers[0].CPUPercent == nil || *m.Brokers[0].CPUPercent <= 49 {
		t.Fatal(m)
	}
}
func TestSourceAdaptiveTTLAndCachedBuild(t *testing.T) {
	s := ClusterMetricState{now: metricClock(1000)}
	if !s.NeedsSweep() || s.SweepTTLMS() != 8000 {
		t.Fatal(s)
	}
	s.StoreSweep(1000, 20*time.Second)
	if s.SweepTTLMS() != 60000 || s.NeedsSweep() {
		t.Fatal(s)
	}
	m := s.BuildCached(nil)
	if m.TotalMessages != 1000 || len(m.Throughput) != 1 {
		t.Fatal(m)
	}
	if m = s.BuildCached(nil); len(m.Throughput) != 1 {
		t.Fatal(m)
	}
}
func TestSourceThroughputRate(t *testing.T) {
	s := ClusterMetricState{now: metricClock(1000)}
	s.Build(0, nil)
	s.now = metricClock(2000)
	m := s.Build(100, nil)
	if m.PrometheusAvailable || m.MessagesPerSec <= 99 || m.MessagesPerSec >= 101 {
		t.Fatal(m)
	}
}
func TestMetricBoundaryOrderingAndTopicRate(t *testing.T) {
	s := ClusterMetricState{now: metricClock(1000)}
	if s.TopicRate("a", -1) != nil || s.TopicRate("a", 10) != nil {
		t.Fatal("baseline")
	}
	s.now = metricClock(1499)
	if s.TopicRate("a", 20) != nil {
		t.Fatal("early must keep baseline")
	}
	s.now = metricClock(1500)
	r := s.TopicRate("a", 20)
	if r == nil || *r != 20 {
		t.Fatal(r)
	}
	s.now = metricClock(2000)
	r = s.TopicRate("a", 0)
	if r == nil || *r != 0 {
		t.Fatal(r)
	}
	for i := int64(0); i < 130; i++ {
		s.now = metricClock(3000 + i*1000)
		s.Build(i, nil)
	}
	m := s.Build(0, nil)
	if len(m.Throughput) != 120 || m.MessagesPerSec != 0 {
		t.Fatal(m)
	}
	samples := ParsePrometheus("x NaN\nx +Inf\nx -Inf\nx bad\nx{instance=\"b\",node=\"a\"} 1 42\nx{broken\n")
	if len(samples) != 1 || samples[0].Labels["instance"] != "b" {
		t.Fatal(samples)
	}
	text := "unknown{instance=\"z\"} 1\njvm_memory_bytes_max{instance=\"b\"} -1\njvm_memory_bytes_max{instance=\"b\"} 7\nredpanda_kafka_partitions{instance=\"a\"} 3\n"
	m = s.Build(0, &text)
	if len(m.Brokers) != 3 || m.Brokers[0].Instance != "a" || m.Brokers[1].Instance != "b" || m.Brokers[2].Instance != "z" || m.Brokers[1].MemoryTotalBytes == nil || *m.Brokers[1].MemoryTotalBytes != 7 {
		t.Fatal(m)
	}
	s.lastSweepMS = math.MaxInt64
	if s.SweepTTLMS() != math.MaxInt64 {
		t.Fatal("saturating adaptive TTL")
	}
}
func TestPrometheusUsesSharedRustFloatSyntax(t *testing.T) {
	s := ParsePrometheus("overflow 1e999\nnegative -1e999\nlower nan\nupper NAN\nsource_skips NaN\nsource_skips +Inf\nsource_skips -Inf\n")
	if len(s) != 4 || !math.IsInf(s[0].Value, 1) || !math.IsInf(s[1].Value, -1) || !math.IsNaN(s[2].Value) || !math.IsNaN(s[3].Value) {
		t.Fatal(s)
	}
}
func TestSourceMetricMaxIgnoresNaNWhenOtherOperandFinite(t *testing.T) {
	s := ClusterMetricState{now: metricClock(1000)}
	text := "jvm_memory_bytes_max nan\n"
	m := s.Build(0, &text)
	if len(m.Brokers) != 1 || m.Brokers[0].MemoryTotalBytes == nil || *m.Brokers[0].MemoryTotalBytes != 0 {
		t.Fatal(m)
	}
	s.lastTotal = &totalSample{ts: 1000, total: 0}
	s.now = metricClock(2000)
	text = "redpanda_cpu_busy_seconds_total nan\n"
	s.lastCPU = map[string]cpuSample{"broker": {ts: 1000, value: 0}}
	m = s.Build(100, &text)
	if m.Brokers[0].CPUPercent == nil || !math.IsNaN(*m.Brokers[0].CPUPercent) {
		t.Fatal(m)
	}
}
func TestSourceCPUClampPreservesNaN(t *testing.T) {
	s := ClusterMetricState{now: metricClock(2000), lastCPU: map[string]cpuSample{"broker": {ts: 1000, value: 0}}}
	text := "redpanda_cpu_busy_seconds_total nan\n"
	m := s.Build(0, &text)
	if len(m.Brokers) != 1 || m.Brokers[0].CPUPercent == nil || !math.IsNaN(*m.Brokers[0].CPUPercent) {
		t.Fatal(m)
	}
}
