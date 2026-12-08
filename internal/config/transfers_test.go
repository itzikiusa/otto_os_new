package config

import "testing"

func TestTransferArtifactBudgetConfiguration(t *testing.T) {
	unset(t, "OTTO_TRANSFER_SPOOL_BYTES")
	if got := Load().TransferSpoolBytes; got != 512*1024*1024 {
		t.Fatalf("default transfer budget=%d", got)
	}
	for _, raw := range []string{"", "0", "-1", "abc", "9223372036854775808", " 1024"} {
		t.Setenv("OTTO_TRANSFER_SPOOL_BYTES", raw)
		if got := Load().TransferSpoolBytes; got != -1 {
			t.Fatalf("invalid budget %q silently accepted as %d", raw, got)
		}
	}
	t.Setenv("OTTO_TRANSFER_SPOOL_BYTES", "6442450944")
	if got := Load().TransferSpoolBytes; got != 6442450944 {
		t.Fatalf("explicit larger budget lost: %d", got)
	}
}
