// Package sampler ports source sysinfo sampling state/formulas. The native
// adapter supplies raw counters; no library-defined memory/CPU percentages are
// substituted for the source formulas.
package sampler

import (
	"errors"
	"math"
	"math/bits"
	"sync"
	"time"
)

const MinimumCPUInterval = 200 * time.Millisecond

type Metric struct {
	CPUPct, MemUsedMB, MemTotalMB, MemPct, LoadAvg1, ProcessRSSMB, ProcessCPUPct float64
	ActiveSessions                                                               uint32
}
type CPUTicks struct{ User, System, Idle, Nice int32 }
type Clock struct {
	TicksPerSecond               float64
	TimebaseNumer, TimebaseDenom uint32
	CPUs                         []CPUTicks
}
type Memory struct {
	TotalBytes, PageSize                                       uint64
	InternalPages, PurgeablePages, WiredPages, CompressedPages uint32
}
type Process struct {
	Present                                                                       bool
	ResidentBytes, TotalUser, TotalSystem, ThreadUser, ThreadSystem, AbsoluteTime uint64
}
type Reader interface {
	Clock() (Clock, error)
	CPUs() ([]CPUTicks, error)
	Memory() (Memory, error)
	Process() (Process, error)
	LoadAverage() (float64, error)
	Hostname() (string, error)
}
type Options struct {
	Sleep func(time.Duration)
	Now   func() time.Time
}
type Sampler struct {
	mu                 sync.Mutex
	reader             Reader
	sleep              func(time.Duration)
	now                func() time.Time
	cpuAt              time.Time
	cpuSet, clockSet   bool
	clock              Clock
	clockValid         bool
	clockAt            time.Time
	interval           float64
	cpus               []CPUTicks
	cpu                float32
	memory             Memory
	oldUser, oldSystem uint64
	processCPU         float32
}

func NewWithReader(reader Reader, options Options) (*Sampler, error) {
	if reader == nil {
		return nil, errors.New("usage sampler: nil native reader")
	}
	if options.Sleep == nil {
		options.Sleep = time.Sleep
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	clock, err := reader.Clock()
	return &Sampler{reader: reader, sleep: options.Sleep, now: options.Now, clock: clock, clockValid: err == nil && clock.TicksPerSecond > 0 && clock.TimebaseNumer > 0 && clock.TimebaseDenom > 0}, nil
}
func (s *Sampler) Host() string {
	host, err := s.reader.Hostname()
	if err != nil {
		return "localhost"
	}
	return host
}
func satAdd(a, b uint64) uint64 {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return math.MaxUint64
	}
	return sum
}
func satSub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}
func MemoryUsed(m Memory) uint64 {
	pages := satAdd(satAdd(satSub(uint64(m.InternalPages), uint64(m.PurgeablePages)), uint64(m.WiredPages)), uint64(m.CompressedPages))
	hi, lo := bits.Mul64(pages, m.PageSize)
	if hi != 0 {
		return math.MaxUint64
	}
	return lo
}
func CPUUsage(old, next []CPUTicks) float32 {
	var sum float32
	for i, cpu := range next {
		busy := int64(cpu.User) + int64(cpu.System) + int64(cpu.Nice)
		idle := int64(cpu.Idle)
		if i < len(old) {
			prev := old[i]
			busy -= int64(prev.User) + int64(prev.System) + int64(prev.Nice)
			idle = int64(int32SaturatingSub(cpu.Idle, prev.Idle))
		}
		usage := float32(busy) / float32(busy+idle) * 100
		if math.IsNaN(float64(usage)) {
			usage = 0
		}
		sum += usage
	}
	if len(next) == 0 {
		return 0
	}
	return sum / float32(len(next))
}
func int32SaturatingSub(a, b int32) int32 {
	n := int64(a) - int64(b)
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	if n < math.MinInt32 {
		return math.MinInt32
	}
	return int32(n)
}
func (s *Sampler) refreshCPU() {
	now := s.now()
	if s.cpuSet && now.Sub(s.cpuAt) < MinimumCPUInterval {
		return
	}
	s.cpuAt = now
	s.cpuSet = true
	next, err := s.reader.CPUs()
	if err != nil {
		s.cpu = 0
		return
	}
	s.cpu = CPUUsage(s.cpus, next)
	s.cpus = append([]CPUTicks{}, next...)
}
func (s *Sampler) processInterval() float64 {
	now := s.now()
	if s.clockSet && now.Sub(s.clockAt) < MinimumCPUInterval {
		return s.interval
	}
	next, err := s.reader.CPUs()
	if err != nil {
		return 0
	}
	var ticks uint32
	count := min(len(s.clock.CPUs), len(next))
	for i := 0; i < count; i++ {
		old, now := s.clock.CPUs[i], next[i]
		a := [4]uint32{uint32(old.User), uint32(old.System), uint32(old.Idle), uint32(old.Nice)}
		b := [4]uint32{uint32(now.User), uint32(now.System), uint32(now.Idle), uint32(now.Nice)}
		for k := 0; k < 4; k++ {
			if b[k] > a[k] {
				ticks += b[k] - a[k]
			}
		}
	}
	s.clock.CPUs = append([]CPUTicks{}, next...)
	s.clockAt = now
	s.clockSet = true
	base := float64(ticks) / float64(count) * (1e9 / s.clock.TicksPerSecond)
	if base < 2e8 {
		s.interval = 2e8
	} else {
		s.interval = base / (float64(s.clock.TimebaseNumer) / float64(s.clock.TimebaseDenom))
	}
	return s.interval
}
func (s *Sampler) Sample(active uint32) Metric {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshCPU()
	s.sleep(MinimumCPUInterval)
	s.refreshCPU()
	if memory, err := s.reader.Memory(); err == nil {
		s.memory = memory
	}
	interval := float64(0)
	if s.clockValid {
		interval = s.processInterval()
	}
	process, err := s.reader.Process()
	var rss, pcpu float64
	if err == nil && process.Present {
		if s.clockValid {
			previous := satAdd(s.oldSystem, s.oldUser)
			if interval > 0.000001 && previous > 0 {
				delta := satSub(satAdd(process.TotalUser, process.TotalSystem), previous)
				if delta > 0 {
					s.processCPU = float32(float64(delta) / interval * 100)
				}
			}
			s.oldUser = process.TotalUser
			s.oldSystem = process.TotalSystem
		} else {
			taskTime := satAdd(satAdd(satAdd(process.ThreadUser, process.ThreadSystem), process.TotalUser), process.TotalSystem)
			delta := satSub(taskTime, s.oldUser)
			if taskTime < s.oldUser {
				delta = taskTime
			}
			elapsed := satSub(process.AbsoluteTime, s.oldSystem)
			if process.AbsoluteTime < s.oldSystem {
				elapsed = process.AbsoluteTime
			}
			s.oldUser = taskTime
			s.oldSystem = process.AbsoluteTime
			if elapsed == 0 {
				s.processCPU = 0
			} else {
				s.processCPU = float32(float64(delta) * 100 / float64(elapsed))
			}
		}
		rss = float64(process.ResidentBytes) / 1048576
		pcpu = float64(s.processCPU)
	}
	load, _ := s.reader.LoadAverage()
	total, used := float64(s.memory.TotalBytes), float64(MemoryUsed(s.memory))
	percent := float64(0)
	if total > 0 {
		percent = used / total * 100
	}
	return Metric{float64(s.cpu), used / 1048576, total / 1048576, percent, load, rss, pcpu, active}
}
