package state

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestThreadFlowPresetSchemaRewriteUpgradeAndSignedAdoption(t *testing.T) {
	ctx := context.Background()
	migrations, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	boundary := slices.IndexFunc(migrations, func(m migration) bool { return m.version == 265 })
	if boundary == -1 {
		t.Fatal("expected the append-only Thread Flow migration")
	}
	appendix := migrations[boundary]
	const config = `{"instructions":"saved before upgrade","default_step_budget_secs":600}`
	for _, tc := range []struct {
		name                 string
		lineage              ExistingLineage
		wantVersion, missing int
	}{
		{"rewrite-default", 0, 265, 257},
		{"rewrite-verified", ExistingRewrite, 265, 257},
		{"signed-release", ExistingRelease0710, 257, 265},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var path, predecessorLedger, firstOpenLedger string
			if tc.lineage == ExistingRelease0710 {
				path = existingReleaseFixture(t)
			} else {
				path = filepath.Join(t.TempDir(), "otto.db")
			}
			seed, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			seed.SetMaxOpenConns(1)
			if tc.lineage != ExistingRelease0710 {
				if err := bootstrapWithMigrations(ctx, seed, path, migrations[:boundary]); err != nil {
					t.Fatal(err)
				}
				if count := scalar(t, seed, "SELECT count(*) FROM sqlite_schema WHERE name='thread_flow_presets'"); count != 0 {
					t.Fatal("previous rewrite unexpectedly had the Thread Flow table")
				}
			} else {
				if _, err := seed.Exec(`INSERT INTO thread_flow_presets VALUES(?,?,'Saved override','unchanged','feature','split','/feat',1,?,'fixture-owner','2026-12-05T00:00:00Z','2026-12-06T00:00:00Z')`,
					"feature-implementation@fixture-workspace", "fixture-workspace", config); err != nil {
					t.Fatal(err)
				}
			}
			predecessorLedger = existingLedgerWitness(t, seed)
			if err := seed.Close(); err != nil {
				t.Fatal(err)
			}
			open := Open
			if tc.lineage != 0 {
				open = func(ctx context.Context, path string) (*Store, error) {
					return OpenExistingProfile(ctx, path, tc.lineage)
				}
			}
			for i := 0; i < 2; i++ {
				store, err := open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				var digest string
				if err := store.Reader.QueryRow("SELECT hex(checksum) FROM _sqlx_migrations WHERE version=?", tc.wantVersion).Scan(&digest); err != nil {
					store.Close()
					t.Fatal(err)
				}
				got, err := hex.DecodeString(digest)
				if err != nil || string(got) != string(appendix.checksum[:]) ||
					scalar(t, store.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version="+fmt.Sprint(tc.missing)) != 0 {
					store.Close()
					t.Fatal("Thread Flow migration ownership or checksum changed")
				}
				ledger := existingLedgerWitness(t, store.Reader)
				if (tc.lineage == ExistingRelease0710 && ledger != predecessorLedger) ||
					(tc.lineage != ExistingRelease0710 && !strings.HasPrefix(ledger, predecessorLedger+";")) ||
					(i == 1 && ledger != firstOpenLedger) {
					store.Close()
					t.Fatal("the migration changed the existing ledger or replayed on reopen")
				}
				firstOpenLedger = ledger
				if tc.lineage == ExistingRelease0710 {
					var raw string
					if err := store.Reader.QueryRow("SELECT config_json FROM thread_flow_presets WHERE id='feature-implementation@fixture-workspace'").Scan(&raw); err != nil || raw != config {
						store.Close()
						t.Fatal("adoption changed the saved signed override", err)
					}
				}
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
