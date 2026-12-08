package usage

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type freshOwnedStarter struct{ started bool }

func (s *freshOwnedStarter) Prepare(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0700)
}
func (s *freshOwnedStarter) Start(context.Context, string, string) (Process, string, error) {
	s.started = true
	return &fixtureProcess{}, "http://synthetic-owned.invalid", nil
}
func TestManagedFileBindingMissingRootDoesNotBlockFreshUnmanagedStartup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "fresh-owned-usage")
	starter := &freshOwnedStarter{}
	engine := StartEngine(context.Background(), DefaultConfig(), dir, EngineOptions{Locate: func(*string) (string, error) { return "/private/synthetic-unmanaged-runtime", nil }, ClickHouse: ClickHouseOptions{Starter: starter, HTTP: &http.Client{Transport: actionTransportFixture{}}}})
	t.Cleanup(func() { _ = engine.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := engine.WaitReady(ctx); err != nil {
		t.Fatal("missing optional private binding blocked starter-owned fresh data setup", err)
	}
	if !starter.started || engine.ClickHouse().DataDir() != filepath.Join(dir, "clickhouse") {
		t.Fatal("fresh unmanaged source startup contract changed")
	}
	if _, err := os.Lstat(filepath.Join(dir, managedRecordName)); !os.IsNotExist(err) {
		t.Fatal("ordinary boot fabricated a managed installation binding", err)
	}
}
func TestManagedFileBindingKeepsConfigAndDataTogetherAndCancelledCommitPreservesOld(t *testing.T) {
	root := t.TempDir()
	state := fileManagedState{root: root}
	previous := "/private/previous/runtime"
	cfg := DefaultConfig()
	cfg.ClickHousePath = &previous
	selection := AnalyticsSelection{Binary: previous, DataDir: "/private/previous/data"}
	if err := state.Commit(context.Background(), cfg, selection); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, managedRecordName))
	if err != nil {
		t.Fatal(err)
	}
	var record fileManagedRecord
	if err = json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(record.Config, cfg) || !reflect.DeepEqual(record.Selection, selection) {
		t.Fatal("file binding split config/runtime/data record", record)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	next := "/private/next/runtime"
	changed := cfg
	changed.ClickHousePath = &next
	if err := state.Commit(ctx, changed, AnalyticsSelection{Binary: next, DataDir: "/private/next/data"}); err == nil {
		t.Fatal("cancelled file binding committed")
	}
	after, err := os.ReadFile(filepath.Join(root, managedRecordName))
	if err != nil || string(after) != string(raw) {
		t.Fatal("cancelled commit changed durable previous record", err)
	}
}
func TestManagedFileBindingRefusesForeignRecordSymlinkAndCorruption(t *testing.T) {
	for _, foreign := range []string{"symlink", "unknown-version"} {
		t.Run(foreign, func(t *testing.T) {
			root := t.TempDir()
			state := fileManagedState{root: root}
			path := filepath.Join(root, managedRecordName)
			sentinel := filepath.Join(t.TempDir(), "foreign")
			if err := os.WriteFile(sentinel, []byte("foreign record bytes"), 0600); err != nil {
				t.Fatal(err)
			}
			if foreign == "symlink" {
				if err := os.Symlink(sentinel, path); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(path, []byte(`{"version":99,"selection":{}}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			binary := "/private/new/runtime"
			cfg := DefaultConfig()
			cfg.ClickHousePath = &binary
			if err := state.Commit(context.Background(), cfg, AnalyticsSelection{Binary: binary, DataDir: "/private/new/data"}); err == nil {
				t.Fatal("foreign/unknown managed record overwritten")
			}
			raw, err := os.ReadFile(sentinel)
			if err != nil || string(raw) != "foreign record bytes" {
				t.Fatal("foreign target changed", err)
			}
			if foreign == "symlink" {
				info, err := os.Lstat(path)
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatal("foreign symlink replaced", err)
				}
			} else {
				raw, err := os.ReadFile(path)
				if err != nil || string(raw) != `{"version":99,"selection":{}}` {
					t.Fatal("unknown record changed", err)
				}
			}
		})
	}
}
