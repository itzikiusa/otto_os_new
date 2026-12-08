package state

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"testing"
)

// Exercise the real bootstrap with the previous build's immutable known set,
// rather than deleting ledger rows or pretending migration196 was never applied.
func TestSourceDelta196RollbackRegistryWarnsAndRetainsAdditiveData(t *testing.T) {
	d, p := historical(t, 195)
	legacy196Rows(t, d, "old")
	d.Close()
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE swarms SET prompt_updated_by='new-editor',prompt_updated_at='2026-10-23T12:00:00Z' WHERE id='sold'`); e != nil {
		s.Close()
		t.Fatal(e)
	}
	s.Close()
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	var previous []migration
	for _, m := range ms {
		if m.version <= 195 {
			previous = append(previous, m)
		}
	}
	if len(previous) != 194 {
		t.Fatal("rollback known registry must equal exact baseline")
	}
	old, e := sql.Open("otto_state_sqlite3", dsn(p, false))
	if e != nil {
		t.Fatal(e)
	}
	defer old.Close()
	old.SetMaxOpenConns(1)
	var output bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	defer slog.SetDefault(original)
	if e = bootstrapWithMigrations(context.Background(), old, p, previous); e != nil {
		t.Fatal("old build rejected additive196", e)
	}
	if !strings.Contains(output.String(), "migration unknown") || !strings.Contains(output.String(), "version=196") {
		t.Fatal("rollback unknown196 warning missing", output.String())
	}
	assert196Ledger(t, old)
	// These inserts and updates use only the previous build's column names.
	legacy196Rows(t, old, "rollback")
	if _, e = old.Exec(`UPDATE swarms SET description='old writer text' WHERE id='sold'`); e != nil {
		t.Fatal(e)
	}
	if scalar(t, old, `SELECT count(*) FROM swarms WHERE id='sold' AND description='old writer text' AND prompt_updated_by='new-editor' AND prompt_updated_at='2026-10-23T12:00:00Z'`) != 1 {
		t.Fatal("old writer damaged unknown editor metadata")
	}
	reader, e := sql.Open("otto_state_sqlite3", dsn(p, true))
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	var name, description string
	if e = reader.QueryRow(`SELECT name,description FROM swarms WHERE id='sold'`).Scan(&name, &description); e != nil || name != "legacy swarm" || description != "old writer text" {
		t.Fatal("previous-schema read failed", e)
	}
	if _, e = reader.Exec(`UPDATE swarms SET description='forbidden' WHERE id='sold'`); e == nil {
		t.Fatal("rollback reader lost read-only ceiling")
	}
	old.Close()
	reader.Close()
	slog.SetDefault(original)
	s, e = Open(context.Background(), p)
	if e != nil {
		t.Fatal("current build reopen after rollback failed", e)
	}
	defer s.Close()
	assert196Ledger(t, s.Reader)
	if scalar(t, s.Reader, `SELECT count(*) FROM swarms WHERE id='srollback' AND prompt_updated_by IS NULL AND prompt_updated_at IS NULL`) != 1 {
		t.Fatal("old-build insertion no longer hasNULL metadata")
	}
}
