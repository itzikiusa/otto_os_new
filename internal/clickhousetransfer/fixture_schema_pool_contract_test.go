package clickhousetransfer

import (
	"context"
	"path/filepath"
	"testing"

	"otto/internal/state"
)

func transferMigrationReceipt(t *testing.T, s *state.Store, executions bool) string {
	t.Helper()
	// Exact execution receipts prove reuse; normalized receipts prove equivalence
	// to an independently cold production Open without relying on timing.
	fields := "version || ':' || description || ':' || success || ':' || hex(checksum)"
	if executions {
		fields += " || ':' || installed_on || ':' || execution_time"
	}
	var snapshot string
	if err := s.Reader.QueryRow("SELECT group_concat(receipt, '|') FROM (SELECT " + fields + " AS receipt FROM _sqlx_migrations ORDER BY version)").Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	var count, invalid int
	if err := s.Reader.QueryRow(`SELECT count(*),sum(CASE WHEN success != 1 OR length(checksum) != 48 THEN 1 ELSE 0 END) FROM _sqlx_migrations`).Scan(&count, &invalid); err != nil || count == 0 || invalid != 0 || snapshot == "" {
		t.Fatal("missing or invalid full production migration ledger", count, invalid, err)
	}
	return snapshot
}

func TestTransferFeatureFixturesReuseOnePristineMigrationExecution(t *testing.T) {
	peer := framedPeer(t, nil, false)
	t.Cleanup(peer.Close)
	first, a, _, _, _ := actualTransferService(t, peer.URL)
	t.Cleanup(func() {
		if err := first.Close(); err != nil {
			t.Error(err)
		}
	})
	second, b, _, _, _ := actualTransferService(t, peer.URL)
	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Error(err)
		}
	})
	if transferMigrationReceipt(t, a, true) != transferMigrationReceipt(t, b, true) {
		t.Fatal("transfer feature fixtures reran full migrations instead of reusing one pristine initialization")
	}
}

func TestTransferFeatureSchemaMatchesIndependentColdProductionOpen(t *testing.T) {
	peer := framedPeer(t, nil, false)
	t.Cleanup(peer.Close)
	service, clone, _, _, _ := actualTransferService(t, peer.URL)
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	cold, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "independent-cold.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cold.Close(); err != nil {
			t.Error(err)
		}
	})
	if transferMigrationReceipt(t, clone, false) != transferMigrationReceipt(t, cold, false) {
		t.Fatal("transfer feature fixture migration/checksum ledger diverged from independent production initialization")
	}
	schema := func(s *state.Store) string {
		var text string
		if err := s.Reader.QueryRow(`SELECT group_concat(item, '|') FROM (SELECT type || ':' || name || ':' || tbl_name || ':' || COALESCE(sql,'') AS item FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY type,name)`).Scan(&text); err != nil || text == "" {
			t.Fatal("missing production schema", err)
		}
		return text
	}
	if schema(clone) != schema(cold) {
		t.Fatal("transfer fixture changed full production schema")
	}
}
