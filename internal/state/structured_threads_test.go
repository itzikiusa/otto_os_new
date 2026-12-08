package state

import (
	"context"
	"database/sql"
	"testing"
)

func TestRewriteThreadStorageRequiresExactMigrationReceipt(t *testing.T) {
	ctx := context.Background()
	store, _ := openTest(t)
	if ready, err := store.HasStructuredThreadStorage(ctx); err != nil || !ready {
		t.Fatalf("qualified rewrite storage = %t, %v", ready, err)
	}
	if err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE _sqlx_migrations SET checksum=zeroblob(48) WHERE version=262")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ready, err := store.HasStructuredThreadStorage(ctx); err == nil || ready {
		t.Fatal("mismatched structured storage receipt did not fail")
	}
	if err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM _sqlx_migrations WHERE version=262")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ready, err := store.HasStructuredThreadStorage(ctx); err != nil || ready {
		t.Fatalf("table presence without the 0262 receipt admitted storage: %t, %v", ready, err)
	}
}

func TestRewriteThreadDraftStorageRequiresExactMigrationReceipts(t *testing.T) {
	ctx := context.Background()
	store, _ := openTest(t)
	if ready, err := store.HasStructuredThreadDraftStorage(ctx); err != nil || !ready {
		t.Fatalf("qualified rewrite draft storage = %t, %v", ready, err)
	}

	updateReceipt := func(statement string) {
		t.Helper()
		if err := store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	updateReceipt("UPDATE _sqlx_migrations SET version=-262 WHERE version=262")
	if ready, err := store.HasStructuredThreadDraftStorage(ctx); err != nil || ready {
		t.Fatalf("draft storage with a missing 0262 receipt = %t, %v", ready, err)
	}
	updateReceipt("UPDATE _sqlx_migrations SET version=262 WHERE version=-262")

	updateReceipt("UPDATE _sqlx_migrations SET success=0 WHERE version=263")
	if ready, err := store.HasStructuredThreadDraftStorage(ctx); err == nil || ready {
		t.Fatalf("draft storage with an unsuccessful 0263 receipt = %t, %v", ready, err)
	}
	updateReceipt("UPDATE _sqlx_migrations SET success=1, checksum=zeroblob(48) WHERE version=263")
	if ready, err := store.HasStructuredThreadDraftStorage(ctx); err == nil || ready {
		t.Fatalf("draft storage with a mismatched 0263 receipt = %t, %v", ready, err)
	}
	updateReceipt("DELETE FROM _sqlx_migrations WHERE version=263")
	if ready, err := store.HasStructuredThreadDraftStorage(ctx); err != nil || ready {
		t.Fatalf("draft storage with a missing 0263 receipt = %t, %v", ready, err)
	}
	if exists, err := tableExists(ctx, store.Reader, "runtime_composer_drafts"); err != nil || !exists {
		t.Fatalf("draft table after deleting the receipt = %t, %v", exists, err)
	}
	if ready, err := store.HasStructuredThreadStorage(ctx); err != nil || !ready {
		t.Fatalf("structured storage with a missing 0263 receipt = %t, %v", ready, err)
	}
}
