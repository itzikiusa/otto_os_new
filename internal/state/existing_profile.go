package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// The first 195 release files through 0196 are already embedded by migrate.go.
// These are the remaining unchanged Rust v0.7.10 bytes.
//
//go:embed release_migrations/*.sql
var releaseMigrationFiles embed.FS

// Release0710RegistrySHA256 binds the exact SQLx registry shared by 0.7.10 and 0.7.11.
const Release0710RegistrySHA256 = "b0b3c4a5c918c060379c36d436199b6eb16725733984d2c613650468e4a3e55f"

type ExistingLineage uint8

const (
	// ExistingRelease0710 is the exact Rust release ledger. Its SQLx rows
	// stay under release ownership, including the original checksums.
	ExistingRelease0710 ExistingLineage = iota + 1
	// ExistingRewrite is the intentionally separate historical Go profile.
	ExistingRewrite
)

var errUnqualifiedExistingProfile = errors.New("state: existing profile lineage could not be qualified")

type extension struct {
	id     string
	tables []string
}

var rewriteExtensions = []extension{
	{"channel-conversation-bindings", []string{"channel_conversation_bindings"}},
	{"native-session-control", []string{"session_agent_state", "session_native_turns", "session_native_items"}},
	{"native-notice-journal", []string{"session_native_notices"}},
}

const extensionLedger = "_otto_go_migrations"
const commonReleaseMigrationCount = 195

func releaseMigrations(rewrite []migration) ([]migration, error) {
	if len(rewrite) < commonReleaseMigrationCount+len(rewriteExtensions) || rewrite[194].version != 196 ||
		rewrite[195].version != 197 || rewrite[196].version != 198 || rewrite[197].version != 199 {
		return nil, errUnqualifiedExistingProfile
	}
	tail, err := readMigrations(releaseMigrationFiles, "release_migrations")
	if err != nil {
		return nil, err
	}
	all := append(append([]migration(nil), rewrite[:commonReleaseMigrationCount]...), tail...)
	if len(all) != 258 || all[195].version != 197 || all[len(all)-1].version != 259 {
		return nil, errUnqualifiedExistingProfile
	}
	h := sha256.New()
	for _, migration := range all {
		fmt.Fprintf(h, "crates/otto-state/migrations/%04d_%s.sql\x00%x\n",
			migration.version, strings.ReplaceAll(migration.description, " ", "_"), migration.checksum)
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != Release0710RegistrySHA256 {
		return nil, errUnqualifiedExistingProfile
	}
	return all, nil
}

// OpenExistingProfile admits an explicit release or isolated rewrite profile.
// The caller holds the canonical daemon profile lock for the store lifetime.
// This first intake accepts clean, offline snapshots without WAL or SHM
// sidecars. A normal startup that must recover a pending WAL needs a separate
// read-only snapshot qualification before selecting this interface.
func OpenExistingProfile(ctx context.Context, path string, lineage ExistingLineage) (*Store, error) {
	return openExistingProfile(ctx, path, lineage, nil)
}

// OpenSelectedReleaseProfile admits an actively selected release. Like
// OpenExistingProfile, it requires the caller to hold the canonical profile
// lock. check must be read-only and runs before any writable SQLite connection.
func OpenSelectedReleaseProfile(ctx context.Context, path string, check func(SelectedReleaseWorkflow) error) (*Store, error) {
	if check == nil {
		return nil, ErrSelectedReleaseWorkflowUnresolved
	}
	return openExistingProfile(ctx, path, ExistingRelease0710, check)
}

func openExistingProfile(ctx context.Context, path string, lineage ExistingLineage, check func(SelectedReleaseWorkflow) error) (*Store, error) {
	plan, err := verifyExistingProfile(ctx, path, lineage, check)
	if err != nil {
		return nil, err
	}
	store, err := openPools(ctx, plan.path, true, func(ctx context.Context, db *sql.DB, path string) error {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(plan.original, info) {
			return errUnqualifiedExistingProfile
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		count, err := readExistingLedger(ctx, tx, lineage, plan.registry)
		if err != nil || count != plan.count {
			return errUnqualifiedExistingProfile
		}
		if lineage == ExistingRelease0710 {
			if err = applyReleaseExtensions(ctx, tx, plan.extensions); err != nil {
				return err
			}
		} else {
			if err := inspectRewriteExtensions(ctx, tx, count); err != nil {
				return err
			}
			for _, m := range plan.registry[count:] {
				if _, err := tx.ExecContext(ctx, string(m.body)); err != nil {
					return fmt.Errorf("extend isolated rewrite lineage: %w", err)
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES(?,?,1,?,0)",
					m.version, m.description, m.checksum[:]); err != nil {
					return err
				}
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return nil, err
	}
	store.existingLineage = lineage
	return store, nil
}

// IsExistingRelease reports whether the store opened through release-profile admission.
func (s *Store) IsExistingRelease() bool {
	return s != nil && s.existingLineage == ExistingRelease0710
}

// VerifyReleaseProfile verifies an inert copied production database using
// the same immutable qualification as the eventual locked release opener.
func VerifyReleaseProfile(ctx context.Context, path string) error {
	_, err := verifyExistingProfile(ctx, path, ExistingRelease0710, nil)
	return err
}

type existingProfilePlan struct {
	path                 string
	original             os.FileInfo
	registry, extensions []migration
	count                int
}

func verifyExistingProfile(ctx context.Context, path string, lineage ExistingLineage, check func(SelectedReleaseWorkflow) error) (existingProfilePlan, error) {
	rewrite, err := migrations()
	if err != nil {
		return existingProfilePlan{}, err
	}
	release, err := releaseMigrations(rewrite)
	if err != nil {
		return existingProfilePlan{}, err
	}
	var registry []migration
	switch lineage {
	case ExistingRelease0710:
		registry = release
	case ExistingRewrite:
		registry = rewrite
	default:
		return existingProfilePlan{}, errUnqualifiedExistingProfile
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return existingProfilePlan{}, errUnqualifiedExistingProfile
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return existingProfilePlan{}, err
	}
	path = filepath.Join(parent, filepath.Base(path))
	original, err := cleanExistingDatabase(path)
	if err != nil {
		return existingProfilePlan{}, err
	}
	// The release already includes 0232 in its SQLx ledger. Only the
	// divergent 0197–0199 Go files are adopted into the extension ledger.
	extensions := rewrite[commonReleaseMigrationCount : commonReleaseMigrationCount+len(rewriteExtensions)]
	var admission func(rowsQueryer) error
	if check != nil {
		admission = func(reader rowsQueryer) error {
			current, err := cleanExistingDatabase(path)
			if err != nil || !sameExistingDatabase(original, current) {
				return errUnqualifiedExistingProfile
			}
			return inspectSelectedReleaseWorkflows(ctx, reader, check)
		}
	}
	installed, err := inspectExistingProfileWithAdmission(ctx, path, lineage, registry, extensions, admission)
	if err != nil {
		return existingProfilePlan{}, err
	}
	current, err := cleanExistingDatabase(path)
	if err != nil || !sameExistingDatabase(original, current) {
		return existingProfilePlan{}, errUnqualifiedExistingProfile
	}
	return existingProfilePlan{path: path, original: original, registry: registry,
		extensions: extensions, count: installed}, nil
}

func cleanExistingDatabase(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errUnqualifiedExistingProfile
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return nil, errUnqualifiedExistingProfile
		}
	}
	return info, nil
}

func sameExistingDatabase(a, b os.FileInfo) bool {
	return b != nil && b.Mode().IsRegular() && os.SameFile(a, b) &&
		a.Size() == b.Size() && a.ModTime() == b.ModTime()
}

type rowsQueryer interface {
	queryer
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func inspectExistingProfile(ctx context.Context, path string, lineage ExistingLineage, registry, extensions []migration) (int, error) {
	return inspectExistingProfileWithAdmission(ctx, path, lineage, registry, extensions, nil)
}

func inspectExistingProfileWithAdmission(ctx context.Context, path string, lineage ExistingLineage, registry, extensions []migration, admission func(rowsQueryer) error) (int, error) {
	// Immutable SQLite opens only the clean base file; it cannot create WAL or
	// shared-memory files before we have validated its release identity.
	selector := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_query_only=1"}
	reader, err := sql.Open("sqlite3", selector.String())
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	count, err := readExistingLedger(ctx, reader, lineage, registry)
	if err != nil {
		return 0, err
	}
	// Also reject inconsistent Go receipt/schema lengths before opening a
	// writer. Explicit rewrite profiles must never contain a release Go ledger.
	if lineage == ExistingRelease0710 {
		_, err = inspectReleaseExtensions(ctx, reader, extensions)
		if err == nil && admission != nil {
			err = admission(reader)
		}
	} else {
		err = inspectRewriteExtensions(ctx, reader, count)
	}
	return count, err
}

func inspectRewriteExtensions(ctx context.Context, database rowsQueryer, count int) error {
	exists, err := tableExists(ctx, database, extensionLedger)
	if err != nil || exists {
		return errUnqualifiedExistingProfile
	}
	for index, extension := range rewriteExtensions {
		installed := count > commonReleaseMigrationCount+index
		for _, table := range extension.tables {
			if err := verifyExtensionTable(ctx, database, table, installed); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyExtensionTable(ctx context.Context, database rowsQueryer, name string, installed bool) error {
	var kind string
	err := database.QueryRowContext(ctx, "SELECT type FROM sqlite_schema WHERE name=?", name).Scan(&kind)
	if installed && (err != nil || kind != "table") || !installed && !errors.Is(err, sql.ErrNoRows) {
		return errUnqualifiedExistingProfile
	}
	return nil
}

func readExistingLedger(ctx context.Context, database rowsQueryer, lineage ExistingLineage, registry []migration) (int, error) {
	rows, err := database.QueryContext(ctx,
		"SELECT version,description,CAST(success AS INTEGER),checksum,typeof(success),typeof(checksum) FROM _sqlx_migrations ORDER BY version")
	if err != nil {
		return 0, errUnqualifiedExistingProfile
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var version, success int64
		var description, successType, checksumType string
		var checksum []byte
		if err = rows.Scan(&version, &description, &success, &checksum, &successType, &checksumType); err != nil {
			return 0, errUnqualifiedExistingProfile
		}
		if count >= len(registry) || version != registry[count].version || description != registry[count].description ||
			successType != "integer" || success != 1 || checksumType != "blob" || !bytes.Equal(checksum, registry[count].checksum[:]) {
			return 0, fmt.Errorf("%w at SQLx migration %d", errUnqualifiedExistingProfile, version)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if lineage == ExistingRelease0710 && count != len(registry) ||
		lineage == ExistingRewrite && count < 195 {
		return 0, errUnqualifiedExistingProfile
	}
	return count, nil
}

func inspectReleaseExtensions(ctx context.Context, database rowsQueryer, migrations []migration) (bool, error) {
	exists, err := tableExists(ctx, database, extensionLedger)
	if err != nil {
		return false, err
	}
	for _, extension := range rewriteExtensions {
		for _, table := range extension.tables {
			if err := verifyExtensionTable(ctx, database, table, exists); err != nil {
				return false, err
			}
		}
	}
	if !exists {
		return false, nil
	}
	rows, err := database.QueryContext(ctx, "SELECT id, checksum, typeof(checksum) FROM "+extensionLedger)
	if err != nil {
		return false, errUnqualifiedExistingProfile
	}
	defer rows.Close()
	expected := map[string][48]byte{}
	for index, extension := range rewriteExtensions {
		expected[extension.id] = migrations[index].checksum
	}
	for rows.Next() {
		var id, storage string
		var checksum []byte
		if err := rows.Scan(&id, &checksum, &storage); err != nil {
			return false, errUnqualifiedExistingProfile
		}
		sum, ok := expected[id]
		if !ok || storage != "blob" || !bytes.Equal(checksum, sum[:]) {
			return false, errUnqualifiedExistingProfile
		}
		delete(expected, id)
	}
	if len(expected) != 0 || rows.Err() != nil {
		return false, errUnqualifiedExistingProfile
	}
	return true, nil
}

func applyReleaseExtensions(ctx context.Context, tx *sql.Tx, migrations []migration) error {
	installed, err := inspectReleaseExtensions(ctx, tx, migrations)
	if err != nil || installed {
		return err
	}
	if _, err = tx.ExecContext(ctx, "CREATE TABLE "+extensionLedger+" (id TEXT PRIMARY KEY NOT NULL, checksum BLOB NOT NULL CHECK(length(checksum)=48))"); err != nil {
		return err
	}
	for i, extension := range rewriteExtensions {
		if _, err := tx.ExecContext(ctx, string(migrations[i].body)); err != nil {
			return fmt.Errorf("apply Go extension %s: %w", extension.id, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+extensionLedger+"(id,checksum) VALUES(?,?)",
			extension.id, migrations[i].checksum[:]); err != nil {
			return err
		}
	}
	return nil
}
