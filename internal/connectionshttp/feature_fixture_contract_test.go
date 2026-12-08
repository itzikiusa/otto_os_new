package connectionshttp

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/state"
)

func connectionsHTTPFeatureLedger(t *testing.T, store *state.Store) [][]string {
	t.Helper()
	rows, err := store.Reader.Query(`SELECT CAST(version AS TEXT),CAST(success AS TEXT),hex(checksum) FROM _sqlx_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result [][]string
	for rows.Next() {
		var version, success, checksum string
		if err := rows.Scan(&version, &success, &checksum); err != nil {
			t.Fatal(err)
		}
		if success != "1" || checksum == "" {
			t.Fatal("incomplete source migration authority", version, success, checksum)
		}
		result = append(result, []string{version, success, checksum})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(result) == 0 {
		t.Fatal("missing source migration ledger")
	}
	return result
}
func connectionsHTTPFeatureSchema(t *testing.T, store *state.Store) [][]string {
	t.Helper()
	rows, err := store.Reader.Query(`SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_master ORDER BY type,name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result [][]string
	for rows.Next() {
		var kind, name, table, ddl string
		if err := rows.Scan(&kind, &name, &table, &ddl); err != nil {
			t.Fatal(err)
		}
		result = append(result, []string{kind, name, table, ddl})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}
func TestConnectionsHTTPFeatureStoreRetainsProductionSchemaAndMigrationChecksums(t *testing.T) {
	clone := connectionsHTTPFeatureStore(t)
	fresh, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if !reflect.DeepEqual(connectionsHTTPFeatureSchema(t, clone), connectionsHTTPFeatureSchema(t, fresh)) {
		t.Fatal("shared feature template changed actual production schema")
	}
	if !reflect.DeepEqual(connectionsHTTPFeatureLedger(t, clone), connectionsHTTPFeatureLedger(t, fresh)) {
		t.Fatal("shared feature template changed original migration checksums")
	}
}
func TestConnectionsHTTPFeatureStoresOwnIndependentRowsHandlesAndLifetime(t *testing.T) {
	a, b := connectionsHTTPFeatureStore(t), connectionsHTTPFeatureStore(t)
	if a == b || a.Reader == b.Reader || a.Writer == b.Writer {
		t.Fatal("feature stores shared mutable handles")
	}
	database := func(s *state.Store) string {
		t.Helper()
		rows, err := s.Reader.Query(`PRAGMA database_list`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var seq int
			var name, path string
			if err := rows.Scan(&seq, &name, &path); err != nil {
				t.Fatal(err)
			}
			if name == "main" {
				return path
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		t.Fatal("missing independent main database")
		return ""
	}
	pa, pb := database(a), database(b)
	ia, err := os.Stat(pa)
	if err != nil {
		t.Fatal(err)
	}
	ib, err := os.Stat(pb)
	if err != nil {
		t.Fatal(err)
	}
	if pa == pb || os.SameFile(ia, ib) {
		t.Fatal("feature stores share one database inode")
	}
	if _, err := a.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES('private-fixture-isolation','"only-a"')`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := b.Reader.QueryRow(`SELECT count(*) FROM settings WHERE key='private-fixture-isolation'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("clone inherited foreign rows", count, err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("closing one fixture retired another", err)
	}
}

func connectionsHTTPFeatureStore(t *testing.T) *state.Store {
	t.Helper()
	store, err := connectionsHTTPFeatureOpen(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}
