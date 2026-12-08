package daemon

import (
	"testing"

	"otto/internal/config"
	"otto/internal/dbdrivers/clickhouse"
)

func TestDatabaseNativeFileDefaultsAreBoundedAndMatchTransferArtifactBudget(t *testing.T) {
	got := databaseNativeFileLimits(BootOptions{})
	if got.MaxBytes != config.DefaultTransferSpoolBytes || got.MaxColumns != 256 || got.MaxRowsPerBlock != 100000 || got.MaxElements != 1000000 || got.MaxAllocationBytes != 16<<20 {
		t.Fatalf("ordinary application Native file limits: %+v", got)
	}
	selected := databaseNativeFileLimits(BootOptions{TransferSpoolBytes: 6442450944})
	if selected.MaxBytes != 6442450944 || selected.MaxAllocationBytes != got.MaxAllocationBytes {
		t.Fatalf("configured artifact budget changed allocation bound: %+v", selected)
	}
	// Invalid configured values must reach existing validation, never become
	// an unlimited/default file path through silent normalization.
	if invalid := databaseNativeFileLimits(BootOptions{TransferSpoolBytes: -1}); invalid.MaxBytes != -1 {
		t.Fatalf("invalid configured budget was silently replaced: %+v", invalid)
	}
}

func TestDatabaseNativeFileExplicitHostLimitsRemainIndependentValues(t *testing.T) {
	explicit := clickhouse.NativeFileLimits{MaxColumns: 7, MaxRowsPerBlock: 11, MaxElements: 13, MaxAllocationBytes: 4096, MaxBytes: 8192}
	got := databaseNativeFileLimits(BootOptions{NativeFileTransfers: &explicit, TransferSpoolBytes: 12345})
	if got != explicit {
		t.Fatalf("trusted host override changed: %+v != %+v", got, explicit)
	}
	got.MaxBytes = 1
	if explicit.MaxBytes != 8192 {
		t.Fatal("returned limits alias the caller override")
	}
}
