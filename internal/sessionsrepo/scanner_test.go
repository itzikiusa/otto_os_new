package sessionsrepo

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

func TestPublicScannerDelegatesExactSessionProjection(t *testing.T) {
	r, s := setup(t)
	want := create(t, r, input())
	got, e := ScanRow(s.Reader.QueryRowContext(context.Background(), "SELECT "+Columns()+" FROM sessions WHERE id=?", want.ID))
	if e != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("scan=%+v error=%v want=%+v", got, e, want)
	}
	_, e = ScanRow(s.Reader.QueryRowContext(context.Background(), "SELECT "+Columns()+" FROM sessions WHERE id='absent'"))
	if !errors.Is(e, sql.ErrNoRows) {
		t.Fatalf("missing row=%v", e)
	}
	execute(t, s, "UPDATE sessions SET created_at='bad' WHERE id=?", want.ID)
	_, e = ScanRow(s.Reader.QueryRowContext(context.Background(), "SELECT "+Columns()+" FROM sessions WHERE id=?", want.ID))
	if e == nil {
		t.Fatal("public scanner bypassed strict timestamp decoder")
	}
}
