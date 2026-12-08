package notifications_test

import (
	"context"
	"otto/internal/notifications"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestSharedTransactionScanPreservesStrictNoticeDecoder(t *testing.T) {
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "private.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tx, err := store.Writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO notifications(id,created_at,read,kind,severity,title,body) VALUES('private','2026-10-01T00:00:00+00:00',0,'system','info','reminder','private')`); err != nil {
		t.Fatal(err)
	}
	n, err := notifications.ScanRow(tx.QueryRowContext(ctx, "SELECT "+notifications.Columns()+" FROM notifications WHERE id='private'"))
	if err != nil || n.ID != "private" {
		t.Fatal("shared transactional scan", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE notifications SET created_at='not-a-time' WHERE id='private'`); err != nil {
		t.Fatal(err)
	}
	if _, err = notifications.ScanRow(tx.QueryRowContext(ctx, "SELECT "+notifications.Columns()+" FROM notifications WHERE id='private'")); err == nil {
		t.Fatal("strict timestamp bypassed")
	}
}
