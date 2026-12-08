package insights

import (
	"context"
	"os"
	"otto/internal/chronotime"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"path/filepath"
	"testing"
	"time"
)

type serviceFixture struct {
	s         *Service
	store     *state.Store
	bus       *events.Bus
	library   *contextengine.Library
	manager   *sessionmanager.Manager
	providers *meta.Registry
	home      string
}

func newFixture(t *testing.T) *serviceFixture {
	t.Helper()
	dir, home := t.TempDir(), t.TempDir()
	store, e := state.Open(context.Background(), filepath.Join(dir, "state.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, providers, sessionmanager.Options{DataDir: dir, Home: home, Isolated: true})
	library := contextengine.NewLibrary(filepath.Join(dir, "library"))
	s, e := NewService(context.Background(), Options{Store: store, Events: bus, Library: library, Manager: manager, Providers: providers, Home: home})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := s.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return &serviceFixture{s, store, bus, library, manager, providers, home}
}
func TestConcreteServiceInertAndMissingSkillOrHostNeverLaunches(t *testing.T) {
	f := newFixture(t)
	if f.manager.LiveCount() != 0 {
		t.Fatal("constructor launched")
	}
	if _, e := os.Stat(f.s.Directory()); !os.IsNotExist(e) {
		t.Fatal("constructor materialized state", e)
	}
	id, e := f.s.Run(context.Background(), Day, 1, date(2026, 10, 11), Manual)
	if e != nil || id != nil {
		t.Fatal(id, e)
	}
	path, ok := f.library.SkillPath("insights")
	if !ok {
		t.Fatal("skillpath")
	}
	put(t, path, "# Private installed skill")
	id, e = f.s.Run(context.Background(), Day, 1, date(2026, 10, 11), Manual)
	if e != nil || id != nil || f.manager.LiveCount() != 0 {
		t.Fatal(id, e)
	}
	if e = f.s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = f.s.Run(context.Background(), Day, 1, date(2026, 10, 11), Manual); e == nil {
		t.Fatal("accepted closed")
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("closed borrowed state", e)
	}
}
func TestConcreteSchedulerRecordsActualMissingSkillAndStopsOwnedTimer(t *testing.T) {
	f := newFixture(t)
	if e := WriteConfig(f.s.Directory(), Config{Daily: true}); e != nil {
		t.Fatal(e)
	}
	if e := f.s.Start(); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for len(ReadScheduleStatus(f.s.Directory())) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	a := ReadScheduleStatus(f.s.Directory())["daily"]
	if a.Attempts != 1 || a.LastError == nil || a.GaveUp {
		t.Fatal(a)
	}
	if e := f.s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if f.manager.LiveCount() != 0 {
		t.Fatal("launched missing skill")
	}
	if e := f.s.Start(); e == nil {
		t.Fatal("restarted closed")
	}
}

func TestSchedulerSkipsAdoptedCompletedNoActivity(t *testing.T) {
	f := newFixture(t)
	dir := f.s.Directory()
	if err := WriteConfig(dir, Config{Daily: true}); err != nil {
		t.Fatal(err)
	}
	now := date(2026, 10, 23)
	start, end := DuePeriod(Day, now)
	key := PeriodKey(Day, start, end)
	manifest := filepath.Join(dir, "daily", "completion-daily-20261022_20261022.json")
	const completed = `{"run_id":"adopted","complete":true,"no_activity":true}`
	put(t, manifest, completed)
	statusPath := filepath.Join(dir, "schedule-state.json")
	const status = `{"daily":{"period":"daily:20261022_20261022","attempts":1,"last_error":null,"gave_up":false,"no_activity":true,"at":"2026-10-23T01:00:00Z"}}`
	put(t, statusPath, status)

	if err := f.s.Tick(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if attempts := f.s.attempts.Count(key); attempts != 0 {
		t.Fatalf("adopted no-activity period %s consumed %d attempts", key, attempts)
	}
	if f.manager.LiveCount() != 0 || PeriodDone(dir, Day, start, end) {
		t.Fatal("adopted no-activity completion created a session or a report")
	}
	for path, want := range map[string]string{manifest: completed, statusPath: status} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("saved %s changed: %s, %v", filepath.Base(path), got, err)
		}
	}

	put(t, manifest, `{"run_id":"interrupted","complete":false,"no_activity":true,"attempt":1}`)
	if !catchUpAllowed(dir, key) {
		t.Fatal("interrupted no-activity attempt became terminal")
	}
	put(t, manifest, `{"run_id":"lost-report","complete":true,"no_activity":false}`)
	if !catchUpAllowed(dir, key) {
		t.Fatal("missing report became terminal without no-activity completion")
	}
}

func TestConcreteServiceRejectsForeignManagerAndCancelledLifetime(t *testing.T) {
	f := newFixture(t)
	other := newFixture(t)
	o := Options{Store: f.store, Events: f.bus, Library: f.library, Manager: other.manager, Providers: f.providers, Home: f.home}
	if s, e := NewService(context.Background(), o); e == nil {
		s.Close(context.Background())
		t.Fatal("foreign manager")
	}
	o.Manager = f.manager
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := NewService(ctx, o); e == nil {
		t.Fatal("canceled constructor")
	}
}
func TestConcretePendingReservationsExpireWithoutBecomingVisibleRuns(t *testing.T) {
	f := newFixture(t)
	globalActive.mu.Lock()
	globalActive.runs.Register(f.s.Directory(), ActiveRun{RunID: "pending:private", ReportKey: "daily:20261010_20261010", StartedAt: chronotime.Now()})
	globalActive.mu.Unlock()
	rows, e := f.s.Active(context.Background())
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	globalActive.mu.Lock()
	globalActive.runs.RemoveRun(f.s.Directory(), "pending:private")
	globalActive.mu.Unlock()
}
