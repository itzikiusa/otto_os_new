package usage

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/settings"
)

func TestManagedAnalyticsCloneCopiesIndependentFilesAndConfinedLinks(t *testing.T) {
	source, owned := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(source, "nested", "table.bin")
	if err := os.WriteFile(original, []byte("snapshot rows"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested/table.bin", filepath.Join(source, "logical")); err != nil {
		t.Fatal(err)
	}
	clone, err := cloneAnalyticsState(context.Background(), source, owned)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(clone) != owned || clone == source {
		t.Fatal("clone escaped exclusive owned parent", clone)
	}
	copied := filepath.Join(clone, "nested", "table.bin")
	before, err := os.Lstat(original)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Lstat(copied)
	if err != nil || os.SameFile(before, after) {
		t.Fatal("snapshot shared source file inode", err)
	}
	if err := os.WriteFile(copied, []byte("candidate schema writes"), 0600); err != nil {
		t.Fatal(err)
	}
	bytes, err := os.ReadFile(original)
	if err != nil || string(bytes) != "snapshot rows" {
		t.Fatal("candidate clone changed original analytics", err)
	}
	target, err := os.Readlink(filepath.Join(clone, "logical"))
	if err != nil || target != "nested/table.bin" {
		t.Fatal("confined internal link not preserved", target, err)
	}
}
func TestManagedAnalyticsCloneRejectsEscapingLinkAndCancelledAdmission(t *testing.T) {
	source, owned, outside := t.TempDir(), t.TempDir(), t.TempDir()
	sentinel := filepath.Join(outside, "sentinel")
	if err := os.WriteFile(sentinel, []byte("outside bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sentinel, filepath.Join(source, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := cloneAnalyticsState(context.Background(), source, owned); err == nil {
		t.Fatal("escaping analytics link accepted")
	}
	bytes, err := os.ReadFile(sentinel)
	if err != nil || string(bytes) != "outside bytes" {
		t.Fatal("outside link target changed", err)
	}
	emptyParent := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cloneAnalyticsState(ctx, source, emptyParent); err == nil {
		t.Fatal("cancelled snapshot admitted")
	}
	entries, err := os.ReadDir(emptyParent)
	if err != nil || len(entries) != 0 {
		t.Fatal("cancelled admission allocated snapshot", err)
	}
}
func TestManagedSettingsCommitIsAtomicWithRuntimeDataBinding(t *testing.T) {
	_, store := hostSessions(t)
	repo := settings.New(store)
	state := NewSettingsManagedState(repo)
	oldBin, newBin := "/private/old/runtime", "/private/new/runtime"
	oldConfig := DefaultConfig()
	oldConfig.ClickHousePath = &oldBin
	oldSelection := AnalyticsSelection{Binary: oldBin, DataDir: "/private/old/data"}
	if err := state.Commit(context.Background(), oldConfig, oldSelection); err != nil {
		t.Fatal(err)
	}
	if err := store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TRIGGER reject_managed_binding BEFORE UPDATE ON settings WHEN NEW.key='usage_managed_selection' BEGIN SELECT RAISE(ABORT, 'synthetic binding failure'); END")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	newConfig := oldConfig
	newConfig.ClickHousePath = &newBin
	if err := state.Commit(context.Background(), newConfig, AnalyticsSelection{Binary: newBin, DataDir: "/private/new/data"}); err == nil {
		t.Fatal("binding failure reported successful settings commit")
	}
	raw, err := repo.Get(context.Background(), "usage")
	if err != nil {
		t.Fatal(err)
	}
	if got := ConfigFromJSON(raw); !reflect.DeepEqual(got, oldConfig) {
		t.Fatal("usage config partially committed before binding failure", got)
	}
	selected, err := state.Load(context.Background())
	if err != nil || !reflect.DeepEqual(selected, oldSelection) {
		t.Fatal("old runtime/data binding changed on failed transaction", selected, err)
	}
}
