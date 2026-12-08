//go:build darwin && cgo && !usage_sampler_fixture

package sampler

import (
	"math"
	"os"
	"testing"
)

func TestCoordinatorActualDarwinSampler(t *testing.T) {
	if os.Getenv("OTTO_USAGE_TEST_NATIVE_SAMPLER") != "1" {
		t.Skip("coordinator-only native sampling")
	}
	sampler, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		m := sampler.Sample(3)
		for _, n := range []float64{m.CPUPct, m.MemUsedMB, m.MemTotalMB, m.MemPct, m.LoadAvg1, m.ProcessRSSMB, m.ProcessCPUPct} {
			if math.IsNaN(n) || math.IsInf(n, 0) {
				t.Fatal(m)
			}
		}
		if m.MemTotalMB <= 0 || m.ProcessRSSMB <= 0 || m.ActiveSessions != 3 {
			t.Fatal(m)
		}
	}
	if sampler.Host() == "" {
		t.Fatal("empty actual hostname")
	}
}
