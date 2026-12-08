package sampler

import (
	"errors"
	"math"
	"testing"
	"time"
)

type fixtureReader struct {
	calls        int
	processCalls int
	failMemory   bool
}

func (r *fixtureReader) Clock() (Clock, error) {
	return Clock{TicksPerSecond: 100, TimebaseNumer: 1, TimebaseDenom: 1, CPUs: []CPUTicks{{User: 100, Idle: 100}}}, nil
}
func (r *fixtureReader) CPUs() ([]CPUTicks, error) {
	r.calls++
	n := int32(r.calls) * 10
	return []CPUTicks{{User: 100 + n, Idle: 100 + n}, {User: 10 + n, Idle: 30 + n}}, nil
}
func (r *fixtureReader) Memory() (Memory, error) {
	if r.failMemory {
		return Memory{}, errors.New("fixture")
	}
	return Memory{TotalBytes: 1000 * 1048576, PageSize: 4096, InternalPages: 200, PurgeablePages: 50, WiredPages: 20, CompressedPages: 10}, nil
}
func (r *fixtureReader) Process() (Process, error) {
	r.processCalls++
	n := uint64(r.processCalls)
	if n > 2 {
		n = 2
	}
	return Process{Present: true, ResidentBytes: 1048576, TotalUser: 100000000 * n}, nil
}
func (r *fixtureReader) LoadAverage() (float64, error) { return 1.5, nil }
func (r *fixtureReader) Hostname() (string, error)     { return "fixture-host", nil }
func TestSourceTwoRefreshSleepMemoryAndProcessState(t *testing.T) {
	r := &fixtureReader{}
	sleeps := 0
	now := time.Unix(0, 0)
	s, err := NewWithReader(r, Options{Now: func() time.Time { return now }, Sleep: func(d time.Duration) {
		now = now.Add(d)
		if d != 200*time.Millisecond {
			t.Fatal(d)
		}
		sleeps++
	}})
	if err != nil {
		t.Fatal(err)
	}
	m := s.Sample(7)
	if m.CPUPct != 50 || m.MemUsedMB != float64((200-50+20+10)*4096)/1048576 || m.MemPct != m.MemUsedMB/1000*100 || m.ProcessRSSMB != 1 || m.ProcessCPUPct != 0 || m.ActiveSessions != 7 || m.LoadAvg1 != 1.5 || sleeps != 1 || r.calls != 3 {
		t.Fatal(m, sleeps, r.calls)
	}
	second := s.Sample(8)
	if math.Abs(second.ProcessCPUPct-float64(float32(100000000.0/400000000.0*100))) > 0 {
		t.Fatal(second)
	}
	third := s.Sample(9)
	if third.ProcessCPUPct != second.ProcessCPUPct {
		t.Fatal("source zero-delta retains prior CPU", third, second)
	}
	r.failMemory = true
	if m = s.Sample(0); m.MemUsedMB != second.MemUsedMB || m.ActiveSessions != 0 {
		t.Fatal(m)
	}
	if s.Host() != "fixture-host" {
		t.Fatal(s.Host())
	}
}
func TestSourceMemorySaturatingAndCPUSignedCounters(t *testing.T) {
	if n := MemoryUsed(Memory{PageSize: 4096, InternalPages: 1, PurgeablePages: 2, WiredPages: 3, CompressedPages: 4}); n != 7*4096 {
		t.Fatal(n)
	}
	old := []CPUTicks{{User: math.MaxInt32, Idle: 100}}
	next := []CPUTicks{{User: math.MinInt32, Idle: 110}}
	if n := CPUUsage(old, next); n != 100 {
		t.Fatal(n)
	}
	if n := CPUUsage([]CPUTicks{{}}, []CPUTicks{{}}); n != 0 {
		t.Fatal(n)
	}
}

func TestSourceRefreshSkipsFirstCallInsideMinimumInterval(t *testing.T) {
	r := &fixtureReader{}
	now := time.Unix(0, 0)
	s, err := NewWithReader(r, Options{Now: func() time.Time { return now }, Sleep: func(d time.Duration) { now = now.Add(d) }})
	if err != nil {
		t.Fatal(err)
	}
	s.Sample(0)
	if r.calls != 3 {
		t.Fatal(r.calls)
	}
	s.Sample(0)
	if r.calls != 5 {
		t.Fatal("source first refresh must reuse recent CPU counters", r.calls)
	}
}
