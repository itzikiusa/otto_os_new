package daemon

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/state/testfixture"
)

// Only feature fixtures use this lazy sealed template. A helper-process-only
// invocation never opens it. Actual daemon boot, migration, lock, recovery and
// dedicated fresh security fixtures continue to call production state.Open.
var daemonFeatureTemplate struct {
	once sync.Once
	root string
	pool *testfixture.Pool
	err  error
}

func daemonFeaturePool(ctx context.Context) (*testfixture.Pool, error) {
	daemonFeatureTemplate.once.Do(func() {
		root, err := os.MkdirTemp("", "otto-daemon-feature-template-")
		if err != nil {
			daemonFeatureTemplate.err = err
			return
		}
		pool, err := testfixture.New(ctx, root)
		if err != nil {
			daemonFeatureTemplate.err = errors.Join(err, os.RemoveAll(root))
			return
		}
		daemonFeatureTemplate.root = root
		daemonFeatureTemplate.pool = pool
	})
	return daemonFeatureTemplate.pool, daemonFeatureTemplate.err
}
func featureFixtureStore(ctx context.Context, parent string) (*state.Store, error) {
	pool, err := daemonFeaturePool(ctx)
	if err != nil {
		return nil, err
	}
	store, _, err := pool.Clone(ctx, parent)
	return store, err
}

func TestMain(m *testing.M) {
	code := m.Run()
	if daemonFeatureTemplate.pool != nil {
		if err := daemonFeatureTemplate.pool.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "close owned daemon feature template:", err)
			code = 1
		}
	}
	if daemonFeatureTemplate.root != "" {
		if err := os.RemoveAll(daemonFeatureTemplate.root); err != nil {
			fmt.Fprintln(os.Stderr, "remove owned daemon feature template directory:", err)
			code = 1
		}
	}
	os.Exit(code)
}

func daemonFixtureSchema(t *testing.T, store *state.Store) [][]string {
	t.Helper()
	rows, err := store.Reader.Query(`SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY type,name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var schema [][]string
	for rows.Next() {
		var kind, name, table, ddl string
		if err := rows.Scan(&kind, &name, &table, &ddl); err != nil {
			t.Fatal(err)
		}
		schema = append(schema, []string{kind, name, table, ddl})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return schema
}
func daemonFixtureLedger(t *testing.T, store *state.Store) map[int64]string {
	t.Helper()
	rows, err := store.Reader.Query(`SELECT version,checksum FROM _sqlx_migrations WHERE success=1 ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	ledger := map[int64]string{}
	for rows.Next() {
		var version int64
		var checksum []byte
		if err := rows.Scan(&version, &checksum); err != nil {
			t.Fatal(err)
		}
		ledger[version] = hex.EncodeToString(checksum)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ledger
}
func TestFeatureFixtureTemplateRetainsFreshSchemaChecksumsAndPrivateFiles(t *testing.T) {
	ctx := context.Background()
	firstPool, err := daemonFeaturePool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	secondPool, err := daemonFeaturePool(ctx)
	if err != nil || firstPool != secondPool {
		t.Fatal("feature fixtures did not reuse immutable pool", err)
	}
	clone, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer clone.Close()
	// Retain a genuine cold production bootstrap as an independent comparator;
	// no production hook, alternate migration set or preset seed is installed.
	fresh, err := state.Open(ctx, filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if !reflect.DeepEqual(daemonFixtureSchema(t, clone), daemonFixtureSchema(t, fresh)) || !reflect.DeepEqual(daemonFixtureLedger(t, clone), daemonFixtureLedger(t, fresh)) {
		t.Fatal("template changed migration/schema contract")
	}
	cloneDir, err := ownedStateDirectory(ctx, clone)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(cloneDir)
	if err != nil || st.Mode().Perm() != 0700 {
		t.Fatal("clone owner directory mode", st, err)
	}
	var sequence int
	var name, path string
	rows, err := clone.Reader.QueryContext(ctx, `PRAGMA database_list`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		if err := rows.Scan(&sequence, &name, &path); err != nil {
			t.Fatal(err)
		}
		if name == "main" {
			break
		}
	}
	rows.Close()
	st, err = os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("clone owner database mode", st, err)
	}
}
func TestFeatureFixtureApplicationsKeepRowsTokensAndLifetimesIsolated(t *testing.T) {
	first := integrated(t, nil)
	second := integrated(t, nil)
	if first.store == second.store || first.app == second.app || first.app.sessions == second.app.sessions || first.app.eventBus == second.app.eventBus || first.options.AuthLimits == second.options.AuthLimits {
		t.Fatal("mutable runtime dependency was shared")
	}
	user, token := seedAccount(t, first, "private-template-owner", true)
	if _, err := identity.New(second.store).Get(context.Background(), user.ID); err == nil {
		t.Fatal("user leaked between clones")
	}
	if _, err := auth.New(second.store).Authenticate(context.Background(), token); err == nil {
		t.Fatal("token authenticated in another clone")
	}
	var count int
	if err := second.store.Reader.QueryRow(`SELECT count(*) FROM users`).Scan(&count); err != nil || count != 0 {
		t.Fatal("second clone changed", count, err)
	}
	first.app.Close()
	if err := first.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("first lifetime closed second clone", err)
	}
	third, err := featureFixtureStore(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	err = third.Reader.QueryRow(`SELECT id FROM users WHERE username='private-template-owner'`).Scan(new(string))
	if err != sql.ErrNoRows {
		t.Fatal("mutable state contaminated sealed template", err)
	}
}
