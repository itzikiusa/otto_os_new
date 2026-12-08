package adoption

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/state/testfixture"
)

// Reuse only a genuine historical196 schema, never seeded users, credentials,
// live handles or mutable source generations. Capture temporary authority before
// any test-specific environment changes, as required by the existing suite.
var adoptionSourceSchemas = testfixture.NewSource196Suite(filepath.Join("..", "state"))
var adoptionCurrentHostSchemas = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := errors.Join(adoptionSourceSchemas.Close(), adoptionCurrentHostSchemas.Close()); err != nil {
		fmt.Fprintln(os.Stderr, "close owned adoption source schema:", err)
		code = 1
	}
	os.Exit(code)
}

// The few explicit current-host Store contract tests use this separate path.
func adoptionCurrentHostFixtureStore(ctx context.Context, source string) (*state.Store, error) {
	clone, err := adoptionCurrentHostSchemas.Clone(ctx, source)
	if err != nil {
		return nil, err
	}
	var path string
	pathErr := clone.Reader.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path)
	if err := errors.Join(pathErr, clone.Close()); err != nil {
		return nil, err
	}
	// The suite returns an owned nested state.db. Adoption must still receive
	// its original source/otto.db, with every clone handle joined first.
	dir := filepath.Dir(path)
	if !filepath.IsAbs(path) || filepath.Base(path) != "state.db" || filepath.Dir(dir) != source || !strings.HasPrefix(filepath.Base(dir), "otto-state-clone-") {
		return nil, errors.New("unexpected private adoption schema clone path")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("private adoption schema clone must be an ordinary owner-only file")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			return nil, fmt.Errorf("adoption schema clone retained sidecar %s: %v", suffix, err)
		}
	}
	target := filepath.Join(source, "otto.db")
	// Link exclusively, then retire only the closed private clone name. No
	// existing destination can be overwritten, and no template inode is shared.
	if err := os.Link(path, target); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil {
		return nil, err
	}
	if err := os.Remove(dir); err != nil {
		return nil, err
	}
	return state.Open(ctx, target)
}

// Ordinary adoption cases require physical source196, not current-host schema
// with a historical label. Seed only the user/settings values this fixture uses;
// identity/settings initializer behavior is covered by its own repository tests.
func adoptionSeedFixture(ctx context.Context, source, passwordHash string, keep []byte, currentHost bool) (id string, count, version int, err error) {
	if currentHost {
		store, openErr := adoptionCurrentHostFixtureStore(ctx, source)
		if openErr != nil {
			return "", 0, 0, openErr
		}
		defer store.Close()
		user, seedErr := identity.New(store).Create(ctx, "copied-fixture-user", passwordHash, "Copied fixture", true)
		if seedErr != nil {
			return "", 0, 0, seedErr
		}
		if err = settings.New(store).Put(ctx, "network_listener", json.RawMessage(keep)); err != nil {
			return "", 0, 0, err
		}
		if err = store.Reader.QueryRowContext(ctx, `SELECT count(*),max(version) FROM _sqlx_migrations`).Scan(&count, &version); err != nil {
			return "", 0, 0, err
		}
		if err = store.Close(); err != nil {
			return "", 0, 0, err
		}
		return user.ID, count, version, nil
	}
	db, err := adoptionSourceSchemas.Clone(ctx, filepath.Join(source, "otto.db"))
	if err != nil {
		return "", 0, 0, err
	}
	defer db.Close()
	id = core.NewID()
	now := chronotime.Now().RFC3339()
	var compact bytes.Buffer
	if err = json.Compact(&compact, keep); err != nil {
		return "", 0, 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,is_root,disabled,created_at) VALUES(?,?,?,?,1,0,?)`, id, "copied-fixture-user", passwordHash, "Copied fixture", now); err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value_json) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json`, "network_listener", compact.String())
	}
	if err != nil {
		_ = tx.Rollback()
		return "", 0, 0, err
	}
	if err = tx.Commit(); err != nil {
		return "", 0, 0, err
	}
	if err = db.QueryRowContext(ctx, `SELECT count(*),max(version) FROM _sqlx_migrations`).Scan(&count, &version); err != nil {
		return "", 0, 0, err
	}
	registry, err := testfixture.Source196Registry(filepath.Join("..", "state"))
	if err != nil {
		return "", 0, 0, err
	}
	if err = testfixture.ValidateSource196(ctx, db, registry); err != nil {
		return "", 0, 0, err
	}
	if err = adoptionCloseSource196(ctx, db); err != nil {
		return "", 0, 0, err
	}
	return id, count, version, nil
}
func adoptionCloseSource196(ctx context.Context, db *sql.DB) error {
	var busy, pages, done int
	queryErr := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &done)
	// This connection exclusively owns the NEW synthetic source clone. Its
	// mutable seeding used real WAL/FK semantics; finalize the closed capture
	// in DELETE mode so a later mode=ro observer cannot create fresh WAL/SHM.
	// SQLite performs the owned checkpoint/mode transition. Never unlink an
	// unknown sidecar and never alter the generic mutable-clone opener.
	var freezeErr error
	if queryErr == nil && busy == 0 && pages == done {
		var mode string
		freezeErr = db.QueryRowContext(ctx, `PRAGMA journal_mode=DELETE`).Scan(&mode)
		if freezeErr == nil && mode != "delete" {
			freezeErr = errors.New("historical source capture did not finalize in DELETE mode")
		}
	}
	closeErr := db.Close()
	if queryErr != nil || closeErr != nil || freezeErr != nil {
		return errors.Join(queryErr, closeErr, freezeErr)
	}
	if busy != 0 || pages != done {
		return errors.New("historical source checkpoint incomplete")
	}
	return nil
}
