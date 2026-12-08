package telemetrycollector

import (
	"context"
	"os"
	"otto/internal/processidentity"
	usageSampler "otto/internal/usage/sampler"
	"testing"
	"time"
)

type desktopOwnerFixture struct {
	id   processidentity.Basic
	done chan struct{}
}

func (f *desktopOwnerFixture) Identity(context.Context, *processidentity.Inspector) (processidentity.Basic, error) {
	return f.id, nil
}
func (f *desktopOwnerFixture) Done() <-chan struct{} { return f.done }

type desktopReaderFixture struct {
	ids   map[processidentity.PID]processidentity.Basic
	lists int
}

func (f *desktopReaderFixture) InspectBasic(_ context.Context, p processidentity.PID) (*processidentity.Basic, error) {
	v, ok := f.ids[p]
	if !ok {
		return nil, nil
	}
	return &v, nil
}
func (f *desktopReaderFixture) ListBasic(context.Context) ([]processidentity.Basic, error) {
	f.lists++
	out := []processidentity.Basic{}
	for _, v := range f.ids {
		out = append(out, v)
	}
	return out, nil
}

type desktopRawFixture struct {
	coalitions map[processidentity.PID]uint64
}

func (f *desktopRawFixture) Snapshot(context.Context, processidentity.Basic) (usageSampler.ProcessResourceSnapshot, bool, error) {
	return usageSampler.ProcessResourceSnapshot{}, false, nil
}
func (f *desktopRawFixture) LoadAverage(context.Context) (float64, error) { return 0, nil }
func (f *desktopRawFixture) ResourceCoalition(_ context.Context, b processidentity.Basic) (uint64, bool, error) {
	n := f.coalitions[b.PID]
	return n, n != 0, nil
}
func TestDesktopReceiptDiscoveryExactOwnershipCacheAndSamePIDDedup(t *testing.T) {
	uid := uint32(os.Getuid())
	other := uid + 1
	exe := "/owned/dev/otto-desktop"
	host := processidentity.Basic{PID: 44, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 1}}
	ids := map[processidentity.PID]processidentity.Basic{44: host}
	cohorts := map[processidentity.PID]uint64{44: 7}
	paths := []string{"/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.WebContent.xpc/Contents/MacOS/com.apple.WebKit.WebContent", "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.GPU.xpc/Contents/MacOS/com.apple.WebKit.GPU", "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.Networking.xpc/Contents/MacOS/com.apple.WebKit.Networking", "/tmp/com.apple.WebKit.WebContent"}
	for i, p := range paths {
		p := p
		pid := processidentity.PID(50 + i)
		ids[pid] = processidentity.Basic{PID: pid, RealUID: &uid, Executable: &p, Birth: processidentity.Birth{Seconds: 1}}
		cohorts[pid] = 7
	}
	foreign := ids[50]
	foreign.PID = 60
	foreign.RealUID = &other
	ids[60] = foreign
	cohorts[60] = 7
	wrong := ids[50]
	wrong.PID = 61
	ids[61] = wrong
	cohorts[61] = 8
	reader := &desktopReaderFixture{ids: ids}
	raw := &desktopRawFixture{cohorts}
	owner := &desktopOwnerFixture{host, make(chan struct{})}
	now := time.Unix(1, 0)
	r := newDesktopRegistration(nil, nil, owner, host, reader, raw)
	r.now = func() time.Time { return now }
	got, e := r.discover(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 3 || got[0].label != "ui-webcontent" || got[1].label != "ui-gpu" || got[2].label != "ui-network" {
		t.Fatal(got)
	}
	if reader.lists != 1 {
		t.Fatal(reader.lists)
	}
	if _, e = r.discover(context.Background()); e != nil || reader.lists != 1 {
		t.Fatal("cache missed", e, reader.lists)
	}
	now = now.Add(30 * time.Second)
	if _, e = r.discover(context.Background()); e != nil || reader.lists != 2 {
		t.Fatal("cache never refreshed", e, reader.lists)
	}
	all := deduplicateResourceTargets([]resourceTarget{{"daemon", host}, {"desktop", host}, got[0], got[0]})
	if len(all) != 2 || all[0].label != "daemon" {
		t.Fatal("shared PID counted twice", all)
	}
	close(owner.done)
	if _, e = r.discover(context.Background()); e == nil {
		t.Fatal("revoked receipt discovered processes")
	}
}
func TestDesktopRegistrationRejectsMissingRealReceipt(t *testing.T) {
	s := coreService(t)
	if _, e := s.RegisterDesktopHost(context.Background(), nil); e == nil {
		t.Fatal("nil receipt accepted")
	}
}
func TestDesktopCandidateCacheRejectsChangedBirthAndCohort(t *testing.T) {
	uid := uint32(os.Getuid())
	exe := "/owned/host"
	web := "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.WebContent.EnhancedSecurity.xpc/Contents/MacOS/com.apple.WebKit.WebContent.EnhancedSecurity"
	host := processidentity.Basic{PID: 44, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 1}}
	child := processidentity.Basic{PID: 50, RealUID: &uid, Executable: &web, Birth: processidentity.Birth{Seconds: 2}}
	reader := &desktopReaderFixture{ids: map[processidentity.PID]processidentity.Basic{44: host, 50: child}}
	raw := &desktopRawFixture{map[processidentity.PID]uint64{44: 7, 50: 7}}
	owner := &desktopOwnerFixture{host, make(chan struct{})}
	r := newDesktopRegistration(nil, nil, owner, host, reader, raw)
	got, e := r.discover(context.Background())
	if e != nil || len(got) != 1 || got[0].label != "ui-webcontent" {
		t.Fatal(got, e)
	}
	changed := child
	changed.Birth.Fraction = 1
	reader.ids[50] = changed
	if got, e = r.discover(context.Background()); e != nil || len(got) != 0 {
		t.Fatal("cached reusedPID accepted", got, e)
	}
	reader.ids[50] = child
	raw.coalitions[50] = 8
	if got, e = r.discover(context.Background()); e != nil || len(got) != 0 {
		t.Fatal("cached changedcohort accepted", got, e)
	}
	raw.coalitions[50] = 7
	owner.id.Birth.Fraction = 1
	if _, e = r.discover(context.Background()); e == nil {
		t.Fatal("changedhost accepted")
	}
}
func TestDesktopSourceCapIncludesSharedHost(t *testing.T) {
	uid := uint32(os.Getuid())
	exe := "/owned/host"
	web := "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.GPU.xpc/Contents/MacOS/com.apple.WebKit.GPU"
	host := processidentity.Basic{PID: 44, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 1}}
	reader := &desktopReaderFixture{ids: map[processidentity.PID]processidentity.Basic{44: host}}
	raw := &desktopRawFixture{map[processidentity.PID]uint64{44: 7}}
	for p := processidentity.PID(100); p < 130; p++ {
		reader.ids[p] = processidentity.Basic{PID: p, RealUID: &uid, Executable: &web, Birth: processidentity.Birth{Seconds: 1}}
		raw.coalitions[p] = 7
	}
	r := newDesktopRegistration(nil, nil, &desktopOwnerFixture{host, make(chan struct{})}, host, reader, raw)
	got, e := r.discover(context.Background())
	if e != nil || len(got) != 15 {
		t.Fatal(got, e)
	}
	if got[0].identity.PID != 100 || got[14].identity.PID != 114 {
		t.Fatal("nondeterministic cappedselection", got)
	}
}
func TestDesktopCloseFencesBlockedSampleAndJoins(t *testing.T) {
	s := coreService(t)
	cfg := s.Config()
	cfg.Enabled = true
	if e := s.Configure(context.Background(), cfg); e != nil {
		t.Fatal(e)
	}
	uid := uint32(os.Getuid())
	exe := "/owned/host"
	web := "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.GPU.xpc/Contents/MacOS/com.apple.WebKit.GPU"
	host := processidentity.Basic{PID: 44, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 1}}
	child := processidentity.Basic{PID: 50, RealUID: &uid, Executable: &web, Birth: processidentity.Birth{Seconds: 2}}
	reader := &desktopReaderFixture{ids: map[processidentity.PID]processidentity.Basic{44: host, 50: child}}
	cohort := &desktopRawFixture{map[processidentity.PID]uint64{44: 7, 50: 7}}
	raw := &rawResourceFixture{snapshots: map[processidentity.PID]usageSampler.ProcessResourceSnapshot{50: {Identity: child, Process: usageSampler.Process{Present: true, ResidentBytes: 1048576}}}}
	s.sampler = newResourceSampler(raw)
	s.sampler.identity = reader
	r := newDesktopRegistration(s, nil, &desktopOwnerFixture{host, make(chan struct{})}, host, reader, cohort)
	s.desktop = r
	arrived, resume := make(chan struct{}), make(chan struct{})
	s.samplePublish = &samplePublishBarrier{arrived, resume}
	done := make(chan error, 1)
	go func() { done <- s.sampleResources(context.Background()) }()
	<-arrived
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := r.Close(ctx); e == nil {
		close(resume)
		t.Fatal("blocked sample claimed joined")
	}
	close(resume)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if e := r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.points.points {
		if p.Process == "ui-gpu" {
			t.Fatal("revoked sample published", p)
		}
	}
}
func TestDesktopServiceCloseJoinsRetainedRegistration(t *testing.T) {
	s := coreService(t)
	r := newDesktopRegistration(s, nil, &desktopOwnerFixture{done: make(chan struct{})}, processidentity.Basic{}, nil, nil)
	s.desktop = r
	if !r.begin() {
		t.Fatal("private admitted sample not accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e := s.Close(ctx); e == nil || s.ShutdownComplete() {
		r.active.Done()
		t.Fatal("service freed borrowed lifetime before desktop joined", e)
	}
	r.active.Done()
	if e := s.Close(context.Background()); e != nil || !s.ShutdownComplete() {
		t.Fatal(e)
	}
	if r.valid() {
		t.Fatal("service left receipt registration admitted")
	}
}
