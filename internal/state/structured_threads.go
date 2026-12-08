package state

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
)

// HasStructuredThreadStorage recognizes the admitted release schema or the
// exact rewrite migration. The mere presence of similarly named tables does
// not establish the layout or ownership of stored structured sessions.
func (s *Store) HasStructuredThreadStorage(ctx context.Context) (bool, error) {
	if s.IsExistingRelease() {
		return true, nil
	}
	return s.hasRewriteMigrationReceipt(ctx, "0262_structured_runtime.sql", "state: invalid rewrite structured-session migration receipt")
}

// HasStructuredThreadDraftStorage recognizes the admitted release or the
// exact rewrite migrations for structured sessions and composer drafts.
func (s *Store) HasStructuredThreadDraftStorage(ctx context.Context) (bool, error) {
	if s.IsExistingRelease() {
		return true, nil
	}
	if ready, err := s.HasStructuredThreadStorage(ctx); err != nil || !ready {
		return ready, err
	}
	return s.hasRewriteMigrationReceipt(ctx, "0263_runtime_composer_drafts.sql", "state: invalid rewrite composer draft migration receipt")
}

func (s *Store) hasRewriteMigrationReceipt(ctx context.Context, filename, invalidReceipt string) (bool, error) {
	migration, err := readMigration(migrationFiles, "migrations", filename)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var success bool
	var checksum []byte
	err = s.Reader.QueryRowContext(ctx, "SELECT success, checksum FROM _sqlx_migrations WHERE version=?", migration.version).
		Scan(&success, &checksum)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !success || !bytes.Equal(checksum, migration.checksum[:]) {
		return false, errors.New(invalidReceipt)
	}
	return true, nil
}
