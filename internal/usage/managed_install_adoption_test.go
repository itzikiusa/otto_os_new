package usage

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type adoptionRejectingStarter struct {
	mu                           sync.Mutex
	previousBinary, originalData string
	openedOriginal               bool
	newStarts                    int
}

func (s *adoptionRejectingStarter) Start(_ context.Context, binary, data string) (Process, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if binary != s.previousBinary {
		s.newStarts++
		if data == s.originalData {
			s.openedOriginal = true
		}
		return nil, "", errors.New("synthetic new runtime validation failed")
	}
	// A future transactional rollback may reopen only the previous runtime/data.
	// This process is a pure Go fixture; no PID is signalled or child launched.
	return &fixtureProcess{}, "http://synthetic-adoption.invalid", nil
}

type adoptionFailureFixture struct {
	engine       *Engine
	starter      *adoptionRejectingStarter
	previous     string
	data, canary string
}

func newAdoptionFailureFixture(t *testing.T) adoptionFailureFixture {
	t.Helper()
	e := actionEngineFixture(t)
	previous := filepath.Join(e.dir, "previous-working-clickhouse")
	if err := os.WriteFile(previous, []byte("previous synthetic runtime; never executed"), 0700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(e.dir, "clickhouse")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	canary := filepath.Join(data, "existing-analytics-canary")
	if err := os.WriteFile(canary, []byte("previous analytics bytes must remain"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.ClickHousePath = &previous
	cfg.Enabled = true
	e.config = cfg
	e.bin = previous
	e.selectedArtifact.publish(previous, nil)
	starter := &adoptionRejectingStarter{previousBinary: previous, originalData: data}
	client := &http.Client{Transport: actionTransportFixture{}}
	life, cancel := context.WithCancel(e.ctx)
	e.ch = &ClickHouse{bin: previous, dir: data, starter: starter, http: client, now: time.Now, lifetime: life, cancel: cancel, child: &fixtureProcess{}, endpoint: "http://synthetic-adoption.invalid"}
	e.options = EngineOptions{Locate: func(path *string) (string, error) {
		if path == nil {
			return previous, nil
		}
		return *path, nil
	}, ClickHouse: ClickHouseOptions{Starter: starter, HTTP: client}, Installer: &InstallOptions{
		// Existing injected Installer boundary writes only synthetic owned bytes.
		// This permits testing the actual normal Install action without any shell,
		// curl, real ClickHouse, listener, network or production analytics state.
		Runner: installerFixture{exit: true, write: true}, Home: func() (string, error) { return t.TempDir(), nil },
	}}
	t.Cleanup(func() { _ = e.Close() })
	return adoptionFailureFixture{engine: e, starter: starter, previous: previous, data: data, canary: canary}
}
func assertAdoptionSourcePreserved(t *testing.T, f adoptionFailureFixture) {
	t.Helper()
	got, err := os.ReadFile(f.canary)
	if err != nil || string(got) != "previous analytics bytes must remain" {
		t.Error("original analytics data changed", err)
	}
	got, err = os.ReadFile(f.previous)
	if err != nil || string(got) != "previous synthetic runtime; never executed" {
		t.Error("previous working runtime changed", err)
	}
}

func TestManagedInstallFailureDoesNotReportSuccessfulAdoption(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	path, err := f.engine.InstallClickHouse(context.Background())
	if err == nil || path != "" {
		t.Errorf("normal Install reported success after candidate validation failed: path=%q error=%v", path, err)
	}
	assertAdoptionSourcePreserved(t, f)
}
func TestManagedInstallFailureRetainsPreviousRuntimeAndAnalyticsSelection(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	_, _ = f.engine.InstallClickHouse(context.Background())
	cfg := f.engine.Config()
	if cfg.ClickHousePath == nil || *cfg.ClickHousePath != f.previous || !cfg.Enabled {
		t.Error("failed adoption changed previous config selection", cfg)
	}
	selected, err := f.engine.SelectedClickHouseArtifact(context.Background())
	if err != nil || selected != f.previous {
		t.Error("failed adoption changed shared client artifact selection", selected, err)
	}
	old := f.engine.ClickHouse()
	if old == nil || old.bin != f.previous || old.DataDir() != f.data || !old.ServerAlive() {
		t.Error("failed adoption did not preserve or restore previous runtime/data pair")
	}
	assertAdoptionSourcePreserved(t, f)
}
func TestManagedInstallNeverBootsCandidateOnOriginalAnalyticsState(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	_, _ = f.engine.InstallClickHouse(context.Background())
	f.starter.mu.Lock()
	openedOriginal := f.starter.openedOriginal
	f.starter.mu.Unlock()
	if openedOriginal {
		t.Error("normal Install started the candidate against original analytics state before clone qualification")
	}
	assertAdoptionSourcePreserved(t, f)
}
