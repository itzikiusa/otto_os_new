package usage

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"otto/internal/settings"
)

type adoptionStarterFunc func(context.Context, string, string) (Process, string, error)

func (f adoptionStarterFunc) Start(ctx context.Context, binary, data string) (Process, string, error) {
	return f(ctx, binary, data)
}
func waitAdoptionRestart(t *testing.T, cfg Config, root string, state ManagedState, start Starter) *Engine {
	t.Helper()
	e := StartEngine(context.Background(), cfg, root, EngineOptions{ManagedState: state, Locate: func(path *string) (string, error) {
		if path == nil {
			return "", nil
		}
		return *path, nil
	}, ClickHouse: ClickHouseOptions{Starter: start, HTTP: &http.Client{Transport: actionTransportFixture{}}}})
	t.Cleanup(func() { _ = e.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal("committed analytics pair could not restart", err)
	}
	return e
}
func TestManagedInstallCommitsActualSettingsAndRestartsOnIndependentClone(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	_, store := hostSessions(t)
	state := NewSettingsManagedState(settings.New(store))
	oldProcess := f.engine.ch.child.(*fixtureProcess)
	candidateStarts := 0
	start := adoptionStarterFunc(func(ctx context.Context, binary, data string) (Process, string, error) {
		if binary == f.previous {
			t.Error("successful adoption unexpectedly restarted old runtime")
		}
		if oldProcess.Alive() {
			t.Error("candidate started before original server joined")
		}
		if data == f.data {
			t.Error("candidate received original analytics data")
		}
		raw, err := os.ReadFile(filepath.Join(data, "existing-analytics-canary"))
		if err != nil || string(raw) != "previous analytics bytes must remain" {
			t.Error("candidate clone omitted actual source data", err)
		}
		candidateStarts++
		return &fixtureProcess{}, "http://synthetic-adoption.invalid", nil
	})
	f.engine.options.ClickHouse.Starter = start
	binary, err := f.engine.InstallClickHouseWithState(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := state.Load(context.Background())
	if err != nil || selection.Binary != binary || selection.DataDir == f.data {
		t.Fatal("runtime/data binding not committed", selection, err)
	}
	persisted, err := LoadHostConfig(context.Background(), settings.New(store))
	if err != nil || persisted.ClickHousePath == nil || *persisted.ClickHousePath != binary {
		t.Fatal("public usage config not committed with binding", persisted, err)
	}
	copied := filepath.Join(selection.DataDir, "existing-analytics-canary")
	srcInfo, err := os.Lstat(f.canary)
	if err != nil {
		t.Fatal(err)
	}
	dstInfo, err := os.Lstat(copied)
	if err != nil || os.SameFile(srcInfo, dstInfo) {
		t.Fatal("candidate state shares original inode", err)
	}
	selected, err := f.engine.SelectedClickHouseArtifact(context.Background())
	if err != nil || selected != binary {
		t.Fatal("shared artifact differs from committed runtime", selected, err)
	}
	if err = f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := waitAdoptionRestart(t, persisted, f.engine.dir, state, start)
	if restarted.ClickHouse().DataDir() != selection.DataDir || candidateStarts != 2 {
		t.Fatal("restart did not use committed clone exactly once", candidateStarts, restarted.ClickHouse().DataDir())
	}
	assertAdoptionSourcePreserved(t, f)
}
func TestManagedInstallSettingsFailureRollsBackCandidateAndRestartPair(t *testing.T) {
	f := newAdoptionFailureFixture(t)
	_, store := hostSessions(t)
	repo := settings.New(store)
	state := NewSettingsManagedState(repo)
	parent := filepath.Join(f.engine.dir, "managed-analytics")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	previousClone, err := cloneAnalyticsState(context.Background(), f.data, parent)
	if err != nil {
		t.Fatal(err)
	}
	f.engine.ch.dir = previousClone
	f.data = previousClone
	f.canary = filepath.Join(previousClone, "existing-analytics-canary")
	previousConfig := f.engine.Config()
	previousSelection := AnalyticsSelection{Binary: f.previous, DataDir: previousClone}
	if err = state.Commit(context.Background(), previousConfig, previousSelection); err != nil {
		t.Fatal(err)
	}
	if err = store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("CREATE TRIGGER reject_install_binding BEFORE UPDATE ON settings WHEN NEW.key='usage_managed_selection' BEGIN SELECT RAISE(ABORT, 'synthetic install binding failure'); END")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	var candidate *fixtureProcess
	oldProcess := f.engine.ch.child.(*fixtureProcess)
	start := adoptionStarterFunc(func(ctx context.Context, binary, data string) (Process, string, error) {
		if binary != f.previous {
			if oldProcess.Alive() {
				t.Error("candidate overlaps original process")
			}
			if data == previousClone {
				t.Error("candidate touched sole rollback clone")
			}
			candidate = &fixtureProcess{}
			return candidate, "http://synthetic-adoption.invalid", nil
		}
		if candidate != nil && candidate.Alive() {
			t.Error("old runtime restarted before candidate joined")
		}
		if data != previousClone {
			t.Error("rollback/restart paired old runtime with wrong data", data)
		}
		return &fixtureProcess{}, "http://synthetic-adoption.invalid", nil
	})
	f.engine.options.ClickHouse.Starter = start
	binary, err := f.engine.InstallClickHouseWithState(context.Background(), state)
	if err == nil || binary != "" {
		t.Fatal("failed settings transaction reported Install success", binary, err)
	}
	if candidate == nil || candidate.Alive() {
		t.Fatal("failed candidate was not positively stopped")
	}
	committed, err := state.Load(context.Background())
	if err != nil || !reflect.DeepEqual(committed, previousSelection) {
		t.Fatal("failed transaction changed persisted old pair", committed, err)
	}
	persisted, err := LoadHostConfig(context.Background(), repo)
	if err != nil || !reflect.DeepEqual(persisted, previousConfig) {
		t.Fatal("failed transaction changed persisted usage config", persisted, err)
	}
	if !f.engine.Available() || f.engine.ClickHouse().DataDir() != previousClone {
		t.Fatal("old pair unavailable after commit failure")
	}
	if err = f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := waitAdoptionRestart(t, persisted, f.engine.dir, state, start)
	if restarted.ClickHouse().DataDir() != previousClone {
		t.Fatal("rollback pair did not survive restart")
	}
	assertAdoptionSourcePreserved(t, f)
}
func TestManagedAnalyticsCloneRewritesAbsoluteInTreeLinkIntoIndependentClone(t *testing.T) {
	source, parent := t.TempDir(), t.TempDir()
	path := filepath.Join(source, "table.sql")
	if err := os.WriteFile(path, []byte("source metadata"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(source, "metadata-link")); err != nil {
		t.Fatal(err)
	}
	clone, err := cloneAnalyticsState(context.Background(), source, parent)
	if err != nil {
		t.Fatal("confined absolute metadata link blocked valid snapshot", err)
	}
	link, err := os.Readlink(filepath.Join(clone, "metadata-link"))
	if err != nil || filepath.IsAbs(link) {
		t.Fatal("absolute link still points into source", link, err)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(clone, "metadata-link"))
	if err != nil || resolved != filepath.Join(clone, "table.sql") {
		t.Fatal("metadata link escaped independent clone", resolved, err)
	}
	if err := os.WriteFile(resolved, []byte("candidate schema rewrite"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil || string(original) != "source metadata" {
		t.Fatal("cloned metadata wrote original analytics", err)
	}
}
