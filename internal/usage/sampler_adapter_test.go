package usage

import (
	"otto/internal/usage/sampler"
	"testing"
)

func TestSamplerMetricAdapterPreservesEverySourceField(t *testing.T) {
	raw := sampler.Metric{CPUPct: 1.25, MemUsedMB: 2.5, MemTotalMB: 3.75, MemPct: 4.125, LoadAvg1: 5.5, ProcessRSSMB: 6.75, ProcessCPUPct: 7.125, ActiveSessions: ^uint32(0)}
	metric := MetricFromSample(raw)
	if metric.CPUPct != raw.CPUPct || metric.MemUsedMB != raw.MemUsedMB || metric.MemTotalMB != raw.MemTotalMB || metric.MemPct != raw.MemPct || metric.LoadAvg1 != raw.LoadAvg1 || metric.ProcessRSSMB != raw.ProcessRSSMB || metric.ProcessCPUPct != raw.ProcessCPUPct || metric.ActiveSessions != raw.ActiveSessions {
		t.Fatal(metric)
	}
}
