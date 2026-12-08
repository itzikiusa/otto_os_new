package testfixture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func TestSource196SuiteKeepsPristineLedgerRowsAndCloneLifetimesIndependent(t *testing.T) {
	suite := NewSource196Suite("..")
	defer suite.Close()
	root := t.TempDir()
	firstPath, secondPath := filepath.Join(root, "first.db"), filepath.Join(root, "second.db")
	first, err := suite.Clone(context.Background(), firstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := suite.Clone(context.Background(), secondPath)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if number(t, first, `SELECT count(*) FROM _sqlx_migrations`) != 195 || number(t, first, `SELECT max(version) FROM _sqlx_migrations`) != 196 || number(t, first, `SELECT count(*) FROM sqlite_schema WHERE name='channel_conversation_bindings'`) != 0 {
		t.Fatal("historical clone is not physically source196")
	}
	if !reflect.DeepEqual(ledger(t, first), ledger(t, second)) {
		t.Fatal("historical clone ledger differed")
	}
	if _, err := first.Exec(`INSERT INTO users(id,username,password_hash,created_at)VALUES('first','first','fixture','now')`); err != nil {
		t.Fatal(err)
	}
	if number(t, second, `SELECT count(*) FROM users`) != 0 {
		t.Fatal("mutable historical seed shared across clones")
	}
	if err := suite.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.Ping(); err == nil {
		t.Fatal("closed historical clone remained usable")
	}
	if err := second.Ping(); err != nil {
		t.Fatal("closing template/other clone retired live historical owner", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{firstPath, secondPath} {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatal("private historical clone mode changed", err)
		}
		if err := noSidecars(path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := suite.Clone(context.Background(), filepath.Join(root, "after-close.db")); err == nil {
		t.Fatal("closed historical suite accepted a new clone")
	}
}
func TestSource196SuiteNeverOverwritesCallerFileAndHonorsCancellation(t *testing.T) {
	suite := NewSource196Suite("..")
	defer suite.Close()
	root := t.TempDir()
	path := filepath.Join(root, "owned.db")
	if err := os.WriteFile(path, []byte("caller-owned-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := suite.Clone(context.Background(), path); err == nil {
		t.Fatal("historical clone overwrote a caller file")
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "caller-owned-bytes" {
		t.Fatal("caller file changed", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	other := filepath.Join(root, "canceled.db")
	if _, err := suite.Clone(ctx, other); !errors.Is(err, context.Canceled) {
		t.Fatal("historical clone lost cancellation", err)
	}
	if _, err := os.Lstat(other); !os.IsNotExist(err) {
		t.Fatal("canceled historical clone created output")
	}
	db, err := suite.Clone(context.Background(), filepath.Join(root, "healthy.db"))
	if err != nil {
		t.Fatal("failed clone contaminated pristine historical template", err)
	}
	db.Close()
}
func TestSource196SuiteConcurrentCopiesShareOnlySealedHistoricalTemplate(t *testing.T) {
	suite := NewSource196Suite("..")
	defer suite.Close()
	root := t.TempDir()
	var wg sync.WaitGroup
	failures := make(chan error, 4)
	for _, name := range []string{"a.db", "b.db"} {
		wg.Go(func() {
			db, err := suite.Clone(context.Background(), filepath.Join(root, name))
			if err != nil {
				failures <- err
				return
			}
			var count int
			if err := db.QueryRow(`SELECT count(*) FROM _sqlx_migrations`).Scan(&count); err != nil {
				failures <- err
			} else if count != 195 {
				failures <- errors.New("historical concurrent clone has host ledger")
			}
			failures <- db.Close()
		})
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
}
func TestSource196BuilderRejectsUnpinnedRegistryBeforeCreatingDatabase(t *testing.T) {
	registry, err := Source196Registry("..")
	if err != nil {
		t.Fatal(err)
	}
	registry["migrations"].([]any)[0].(map[string]any)["sha384"] = "forged"
	path := filepath.Join(t.TempDir(), "unqualified.db")
	if _, err := CreateSource196(context.Background(), "..", path, registry); err == nil {
		t.Fatal("historical builder trusted an unpinned registry")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("unqualified historical builder created a database")
	}
}
