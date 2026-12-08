package brokers

import (
	"math"
	"otto/internal/chronotime"
	"otto/internal/rustfloat"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	MaxMetricPoints       = 120
	WatermarkTTLMS  int64 = 8000
	SweepTTLFactor  int64 = 3
)

type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
}

func ParsePrometheus(text string) []Sample {
	out := make([]Sample, 0)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var name, rest string
		labels := map[string]string{}
		if open := strings.IndexByte(line, '{'); open >= 0 {
			close := strings.IndexByte(line[open+1:], '}')
			if close < 0 {
				continue
			}
			close += open + 1
			name = strings.TrimSpace(line[:open])
			for _, part := range strings.Split(line[open+1:close], "\",") {
				part = strings.TrimRight(strings.TrimSpace(part), "\"")
				if k, v, ok := strings.Cut(part, "=\""); ok {
					labels[strings.TrimSpace(k)] = v
				}
			}
			rest = strings.TrimSpace(line[close+1:])
		} else {
			split := strings.IndexFunc(line, unicode.IsSpace)
			if split < 0 {
				continue
			}
			name = line[:split]
			rest = strings.TrimSpace(line[split:])
		}
		parts := strings.Fields(rest)
		if len(parts) == 0 {
			continue
		}
		tok := parts[0]
		if tok == "NaN" || tok == "+Inf" || tok == "-Inf" {
			continue
		}
		v, ok := rustfloat.Parse(tok)
		if !ok {
			continue
		}
		out = append(out, Sample{name, labels, v})
	}
	return out
}
func instanceOf(s Sample) string {
	for _, k := range []string{"instance", "node", "pod", "node_id"} {
		if v, ok := s.Labels[k]; ok {
			return v
		}
	}
	return "broker"
}

type totalSample struct{ ts, total int64 }
type cpuSample struct {
	ts    int64
	value float64
}

// ClusterMetricState is owned under the service's cluster mutex, as in source.
// Its optional test clock does not alter production wall-clock sampling.
type ClusterMetricState struct {
	throughput                 []ThroughputPoint
	lastTotal, cachedWatermark *totalSample
	lastSweepMS                int64
	lastCPU                    map[string]cpuSample
	topicWatermarks            map[string]totalSample
	now                        func() chronotime.Time
}

func (s *ClusterMetricState) clock() chronotime.Time {
	if s.now != nil {
		return s.now()
	}
	return chronotime.Now()
}
func millis(t chronotime.Time) int64 { return t.Unix()*1000 + int64(t.Nanosecond()/1000000) }
func (s *ClusterMetricState) NeedsSweep() bool {
	return s.cachedWatermark == nil || millis(s.clock())-s.cachedWatermark.ts >= s.SweepTTLMS()
}
func (s *ClusterMetricState) SweepTTLMS() int64 {
	v := s.lastSweepMS
	if v > math.MaxInt64/SweepTTLFactor {
		v = math.MaxInt64
	} else {
		v *= SweepTTLFactor
	}
	return max(WatermarkTTLMS, v)
}
func (s *ClusterMetricState) StoreWatermark(total int64) int64 {
	s.cachedWatermark = &totalSample{millis(s.clock()), total}
	return total
}
func (s *ClusterMetricState) StoreSweep(total int64, took time.Duration) int64 {
	s.lastSweepMS = max(0, took.Milliseconds())
	return s.StoreWatermark(total)
}
func (s *ClusterMetricState) CachedTotal() *int64 {
	if s.cachedWatermark == nil {
		return nil
	}
	v := s.cachedWatermark.total
	return &v
}
func (s *ClusterMetricState) TopicRate(name string, count int64) *float64 {
	if count < 0 {
		return nil
	}
	now := millis(s.clock())
	if s.topicWatermarks == nil {
		s.topicWatermarks = map[string]totalSample{}
	}
	if prev, ok := s.topicWatermarks[name]; ok {
		if now-prev.ts < 500 {
			return nil
		}
		dt := float64(now-prev.ts) / 1000
		rate := rustfloat.Max(float64(max(count-prev.total, 0))/dt, 0)
		s.topicWatermarks[name] = totalSample{now, count}
		return &rate
	}
	s.topicWatermarks[name] = totalSample{now, count}
	return nil
}
func (s *ClusterMetricState) recordThroughput(now, total int64) float64 {
	rate := 0.0
	if p := s.lastTotal; p != nil && now > p.ts {
		rate = rustfloat.Max(float64(total-p.total)/(float64(now-p.ts)/1000), 0)
	}
	s.lastTotal = &totalSample{now, total}
	s.throughput = append(s.throughput, ThroughputPoint{TsMS: now, TotalMessages: total, MessagesPerSec: rate})
	if len(s.throughput) > MaxMetricPoints {
		copy(s.throughput, s.throughput[len(s.throughput)-MaxMetricPoints:])
		s.throughput = s.throughput[:MaxMetricPoints]
	}
	return rate
}
func (s *ClusterMetricState) BuildCached(prometheus *string) ClusterMetrics {
	now := s.clock()
	var total int64
	rate := 0.0
	if c := s.cachedWatermark; c != nil {
		total = c.total
		if s.lastTotal == nil || s.lastTotal.ts != c.ts {
			rate = s.recordThroughput(c.ts, total)
		} else if len(s.throughput) > 0 {
			rate = s.throughput[len(s.throughput)-1].MessagesPerSec
		}
	}
	return s.assemble(now, total, rate, prometheus)
}
func (s *ClusterMetricState) Build(total int64, prometheus *string) ClusterMetrics {
	now := s.clock()
	return s.assemble(now, total, s.recordThroughput(millis(now), total), prometheus)
}
func (s *ClusterMetricState) assemble(now chronotime.Time, total int64, rate float64, prometheus *string) ClusterMetrics {
	brokers := make([]BrokerResourceMetrics, 0)
	if prometheus != nil {
		brokers = s.brokersFromPrometheus(millis(now), *prometheus)
	}
	points := append([]ThroughputPoint{}, s.throughput...)
	return ClusterMetrics{Throughput: points, MessagesPerSec: rate, TotalMessages: total, Brokers: brokers, PrometheusAvailable: prometheus != nil, SampledAt: now}
}
func floatPtr(m map[string]float64, key string) *float64 {
	v, ok := m[key]
	if !ok {
		return nil
	}
	return &v
}
func (s *ClusterMetricState) brokersFromPrometheus(now int64, text string) []BrokerResourceMetrics {
	samples := ParsePrometheus(text)
	cpu, used, free, total := map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}
	instances := map[string]bool{}
	extra := map[string][]NamedMetric{}
	for _, v := range samples {
		inst := instanceOf(v)
		instances[inst] = true
		switch v.Name {
		case "redpanda_cpu_busy_seconds_total", "process_cpu_seconds_total", "kafka_cpu_seconds_total":
			cpu[inst] += v.Value
		case "redpanda_memory_allocated_memory", "jvm_memory_bytes_used", "process_resident_memory_bytes":
			used[inst] += v.Value
		case "redpanda_memory_available_memory":
			free[inst] += v.Value
		case "jvm_memory_bytes_max", "machine_memory_bytes":
			total[inst] = rustfloat.Max(total[inst], v.Value)
		}
	}
	for _, v := range samples {
		switch v.Name {
		case "redpanda_kafka_partitions", "redpanda_storage_disk_free_bytes", "redpanda_storage_disk_total_bytes", "kafka_server_replicamanager_partitioncount":
			inst := instanceOf(v)
			extra[inst] = append(extra[inst], NamedMetric{Name: v.Name, Value: v.Value})
		}
	}
	names := make([]string, 0, len(instances))
	for inst := range instances {
		names = append(names, inst)
	}
	sort.Strings(names)
	if s.lastCPU == nil {
		s.lastCPU = map[string]cpuSample{}
	}
	out := make([]BrokerResourceMetrics, 0, len(names))
	for _, inst := range names {
		var percent *float64
		if v, ok := cpu[inst]; ok {
			prev, exists := s.lastCPU[inst]
			s.lastCPU[inst] = cpuSample{now, v}
			if exists && now > prev.ts {
				p := clampCPUPercent((v - prev.value) / (float64(now-prev.ts) / 1000) * 100)
				percent = &p
			}
		}
		u, t := floatPtr(used, inst), floatPtr(total, inst)
		if t == nil && u != nil {
			if f, ok := free[inst]; ok {
				n := *u + f
				t = &n
			}
		}
		gauges := extra[inst]
		if gauges == nil {
			gauges = []NamedMetric{}
		}
		out = append(out, BrokerResourceMetrics{Instance: inst, CPUPercent: percent, MemoryUsedBytes: u, MemoryTotalBytes: t, Extra: gauges})
	}
	return out
}

// Rust clamp uses ordered comparisons: preserve a NaN or signed-zero input
// rather than substituting a max/min number operation's NaN/zero rules.
func clampCPUPercent(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 100000 {
		return 100000
	}
	return value
}
