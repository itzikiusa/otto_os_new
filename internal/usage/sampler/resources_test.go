package sampler

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	"testing"
	"time"
)

type resourceIdentityFixture struct {
	rows  []*processidentity.Basic
	calls int
}

func (f *resourceIdentityFixture) InspectBasic(context.Context, processidentity.PID) (*processidentity.Basic, error) {
	i := min(f.calls, len(f.rows)-1)
	f.calls++
	if i < 0 {
		return nil, nil
	}
	return f.rows[i], nil
}

type resourceCounterFixture struct {
	reads, coalitions, loads int
	clockErr                 error
	process                  Process
	coalition                uint64
}

func (f *resourceCounterFixture) ProcessForPID(processidentity.PID) (Process, error) {
	f.reads++
	return f.process, nil
}
func (f *resourceCounterFixture) Clock() (Clock, error) {
	return Clock{TicksPerSecond: 100, TimebaseNumer: 3, TimebaseDenom: 7, CPUs: []CPUTicks{{User: 11, Idle: 9}}}, f.clockErr
}
func (f *resourceCounterFixture) LoadAverage() (float64, error) { f.loads++; return 2.5, nil }
func (f *resourceCounterFixture) Coalition(processidentity.PID) (uint64, bool, error) {
	f.coalitions++
	return f.coalition, f.coalition != 0, nil
}
func resourceExpected() processidentity.Basic {
	uid := uint32(42)
	exe := "/private/owned/app"
	return processidentity.Basic{PID: 7, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 100, Fraction: 2}}
}
func TestProcessResourcesRetainRawUnitsAndFullIdentity(t *testing.T) {
	expected := resourceExpected()
	identity := &resourceIdentityFixture{rows: []*processidentity.Basic{&expected, &expected}}
	counters := &resourceCounterFixture{process: Process{Present: true, ResidentBytes: 8192, TotalUser: 31, TotalSystem: 17, ThreadUser: 5, ThreadSystem: 3, AbsoluteTime: 77}}
	at := time.Unix(123, 456)
	r := newProcessResources(identity, counters, func() time.Time { return at })
	got, present, err := r.Snapshot(context.Background(), expected)
	if err != nil || !present {
		t.Fatal(got, present, err)
	}
	if got.Process != counters.process || !got.ClockValid || got.Clock.TimebaseNumer != 3 || got.Clock.TimebaseDenom != 7 || got.ObservedAt != at || got.Identity.Birth != expected.Birth || identity.calls != 2 || counters.reads != 1 {
		t.Fatal(got, identity.calls, counters.reads)
	}
}
func TestProcessResourcesRejectIdentityMismatchBeforeAndAfterRead(t *testing.T) {
	for _, kind := range []string{"birth", "uid", "exe", "zombie", "missing"} {
		for _, after := range []bool{false, true} {
			t.Run(kind+map[bool]string{true: "-after", false: "-before"}[after], func(t *testing.T) {
				expected := resourceExpected()
				changed := resourceExpected()
				var current *processidentity.Basic = &changed
				switch kind {
				case "birth":
					changed.Birth.Fraction++
				case "uid":
					u := uint32(99)
					changed.RealUID = &u
				case "exe":
					v := "/private/unrelated/app"
					changed.Executable = &v
				case "zombie":
					changed.Zombie = true
				case "missing":
					current = nil
				}
				rows := []*processidentity.Basic{current}
				wantReads := 0
				if after {
					rows = []*processidentity.Basic{&expected, current}
					wantReads = 1
				}
				identity := &resourceIdentityFixture{rows: rows}
				counters := &resourceCounterFixture{process: Process{Present: true, ResidentBytes: 8192}}
				got, present, err := newProcessResources(identity, counters, time.Now).Snapshot(context.Background(), expected)
				if err != nil || present || got.Process.Present || counters.reads != wantReads {
					t.Fatal(got, present, err, counters.reads, wantReads)
				}
			})
		}
	}
}
func TestProcessResourcesClockFailureKeepsMeasuredRSSAndCancelDoesNoRead(t *testing.T) {
	expected := resourceExpected()
	identity := &resourceIdentityFixture{rows: []*processidentity.Basic{&expected}}
	counters := &resourceCounterFixture{clockErr: errors.New("clock unavailable"), process: Process{Present: true, ResidentBytes: 4096}}
	r := newProcessResources(identity, counters, time.Now)
	got, present, err := r.Snapshot(context.Background(), expected)
	if err != nil || !present || got.ClockValid || got.Process.ResidentBytes != 4096 {
		t.Fatal(got, present, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := identity.calls
	if _, present, err = r.Snapshot(ctx, expected); !errors.Is(err, context.Canceled) || present || identity.calls != before {
		t.Fatal(present, err, identity.calls, before)
	}
	if _, err = r.LoadAverage(ctx); !errors.Is(err, context.Canceled) || counters.loads != 0 {
		t.Fatal(err, counters.loads)
	}
}
func TestProcessResourcesCoalitionRequiresExactCurrentIdentity(t *testing.T) {
	expected := resourceExpected()
	changed := resourceExpected()
	changed.Birth.Fraction++
	identity := &resourceIdentityFixture{rows: []*processidentity.Basic{&expected, &changed}}
	counters := &resourceCounterFixture{coalition: 99}
	r := newProcessResources(identity, counters, time.Now)
	id, present, err := r.ResourceCoalition(context.Background(), expected)
	if err != nil || present || id != 0 || counters.coalitions != 1 {
		t.Fatal(id, present, err, counters.coalitions)
	}
	identity = &resourceIdentityFixture{rows: []*processidentity.Basic{&expected}}
	r = newProcessResources(identity, counters, time.Now)
	id, present, err = r.ResourceCoalition(context.Background(), expected)
	if err != nil || !present || id != 99 {
		t.Fatal(id, present, err)
	}
	counters.coalition = 0
	id, present, err = r.ResourceCoalition(context.Background(), expected)
	if err != nil || present || id != 0 {
		t.Fatal(id, present, err)
	}
}
