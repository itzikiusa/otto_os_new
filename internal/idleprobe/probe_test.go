package idleprobe

import (
	"context"
	"otto/internal/processidentity"
	"otto/internal/usage/sampler"
	"testing"
	"time"
)

type fake struct {
	ids       map[processidentity.PID]processidentity.Basic
	snapshots map[processidentity.PID]sampler.ProcessResourceSnapshot
	coal      map[processidentity.PID]uint64
	changed   bool
}

func (f *fake) InspectBasic(_ context.Context, p processidentity.PID) (*processidentity.Basic, error) {
	b, ok := f.ids[p]
	if !ok {
		return nil, nil
	}
	return &b, nil
}
func (f *fake) ListBasic(context.Context) ([]processidentity.Basic, error) {
	var a []processidentity.Basic
	for _, b := range f.ids {
		a = append(a, b)
	}
	return a, nil
}
func (f *fake) Snapshot(_ context.Context, b processidentity.Basic) (sampler.ProcessResourceSnapshot, bool, error) {
	s, ok := f.snapshots[b.PID]
	return s, ok, nil
}
func (f *fake) ResourceCoalition(_ context.Context, b processidentity.Basic) (uint64, bool, error) {
	n := f.coal[b.PID]
	return n, n != 0, nil
}
func (f *fake) Read(_ context.Context, b processidentity.Basic) (Extra, error) {
	if f.changed {
		a := f.ids[b.PID]
		a.Birth.Seconds++
		f.ids[b.PID] = a
	}
	return Extra{PhysicalFootprint: 10, ReadBytes: 2, WriteBytes: 3}, nil
}
func ident(p, parent uint32, path string) processidentity.Basic {
	u := uint32(501)
	return processidentity.Basic{PID: processidentity.PID(p), PPID: processidentity.PID(parent), RealUID: &u, Executable: &path, Birth: processidentity.Birth{Seconds: uint64(p)}}
}
func fixture() (*fake, []Root) {
	a := ident(10, 1, "/private/App")
	b := ident(20, 1, "/private/daemon")
	c := ident(30, 20, "/private/sql")
	w := ident(40, 1, "/System/WebKit")
	foreign := ident(50, 1, "/System/WebKit")
	f := &fake{ids: map[processidentity.PID]processidentity.Basic{10: a, 20: b, 30: c, 40: w, 50: foreign}, snapshots: map[processidentity.PID]sampler.ProcessResourceSnapshot{}, coal: map[processidentity.PID]uint64{10: 7, 40: 7, 50: 8}}
	for p, b := range f.ids {
		f.snapshots[p] = sampler.ProcessResourceSnapshot{Identity: b, Process: sampler.Process{Present: true, ResidentBytes: 100, TotalUser: 10}, Clock: sampler.Clock{TimebaseNumer: 1, TimebaseDenom: 1}, ClockValid: true}
	}
	return f, []Root{{"desktop", a}, {"daemon", b}}
}
func TestIdleActualRootsDescendantsCohortAndDedup(t *testing.T) {
	f, r := fixture()
	p, e := New(f, f, f, r, func(b, h processidentity.Basic) string {
		if *b.Executable == "/System/WebKit" {
			return "ui-webcontent"
		}
		return ""
	})
	if e != nil {
		t.Fatal(e)
	}
	s, e := p.Sample(context.Background(), time.Unix(100, 0))
	if e != nil || len(s.Members) != 4 || s.RSSBytes != 400 || s.PhysicalFootprintBytes != 40 {
		t.Fatal(s, e)
	}
}
func TestIdleRootIncarnationChangeDenies(t *testing.T) {
	f, r := fixture()
	p, _ := New(f, f, f, r, func(b, h processidentity.Basic) string { return "" })
	b := f.ids[20]
	b.Birth.Seconds++
	f.ids[20] = b
	if _, e := p.Sample(context.Background(), time.Now()); e == nil {
		t.Fatal("reused root accepted")
	}
}
func TestIdleMissingCounterIsIncompleteNotZero(t *testing.T) {
	f, r := fixture()
	delete(f.snapshots, 30)
	p, _ := New(f, f, f, r, func(b, h processidentity.Basic) string { return "" })
	if _, e := p.Sample(context.Background(), time.Now()); e == nil {
		t.Fatal("missing child snapshot converted to zero")
	}
}
func TestIdleExtraCounterIdentityRecheck(t *testing.T) {
	f, r := fixture()
	p, _ := New(f, f, f, r, func(b, h processidentity.Basic) string { return "" })
	f.changed = true
	if _, e := p.Sample(context.Background(), time.Now()); e == nil {
		t.Fatal("extra read identity race accepted")
	}
}
func TestIdleCPUUsesIncarnationAndElapsedWindow(t *testing.T) {
	f, r := fixture()
	p, _ := New(f, f, f, r, func(b, h processidentity.Basic) string { return "" })
	a, e := p.Sample(context.Background(), time.Unix(100, 0))
	if e != nil || a.CPUPercent != nil {
		t.Fatal(a, e)
	}
	for id, s := range f.snapshots {
		s.Process.TotalUser += 100000000
		f.snapshots[id] = s
	}
	b, e := p.Sample(context.Background(), time.Unix(101, 0))
	if e != nil || b.CPUPercent == nil || *b.CPUPercent < 29.99 || *b.CPUPercent > 30.01 {
		t.Fatal(b, e)
	}
}

func TestIdleCanceledSkipsObservation(t *testing.T) {
	f, r := fixture()
	p, _ := New(f, f, f, r, func(b, h processidentity.Basic) string { return "" })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := p.Sample(ctx, time.Now()); e != context.Canceled {
		t.Fatal("canceled observer read", e)
	}
}
func TestIdleWebKitDescendantStillUsesSourceLabel(t *testing.T) {
	f, r := fixture()
	b := f.ids[40]
	b.PPID = 10
	f.ids[40] = b
	s := f.snapshots[40]
	s.Identity = b
	f.snapshots[40] = s
	p, _ := New(f, f, f, r, func(b, h processidentity.Basic) string {
		if *b.Executable == "/System/WebKit" {
			return "ui-webcontent"
		}
		return ""
	})
	out, e := p.Sample(context.Background(), time.Now())
	if e != nil {
		t.Fatal(e)
	}
	for _, m := range out.Members {
		if m.Identity.PID == 40 && m.Label == "ui-webcontent" {
			return
		}
	}
	t.Fatal("descendant bypassed source WebKit label", out)
}
