//go:build otto_clickhouse_interop

package engineintegration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/sqlast"
)

// Requires the same owned real ClickHouse/server/SigV4 peer as the HTTP gate.
// This is actual native Driver -> managed readonly -> account SecretStore signer
// -> independent local S3 protocol validation -> native Driver reimport. It is
// not real AWS/cloud service qualification and never uses existing user secrets.
func TestClickHouseBulkNativeS3PresignInterop(t *testing.T) {
	runS3PresignInterop(t, true)
}
func nativeS3InteropDriver(t *testing.T, parser sqlast.Parser) (*clickhouse.Driver, error) {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join(required(t, "OTTO_CH_INTEROP_ROOT"), "ownership.json"))
	if e != nil {
		t.Fatal(e)
	}
	var selected struct {
		Binary string `json:"server_binary"`
		SHA    string `json:"server_sha256"`
	}
	if e = json.Unmarshal(raw, &selected); e != nil {
		t.Fatal(e)
	}
	const expectedSHA = "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019"
	if !filepath.IsAbs(selected.Binary) || selected.SHA != expectedSHA {
		t.Fatal("owned root-approved source native artifact identity missing")
	}
	scratch, e := os.MkdirTemp("", "otto-native-s3-client-")
	if e != nil {
		return nil, e
	}
	// Registered before the fixture's Database.Close. LIFO therefore joins the
	// database/service's retained original native owners before artifact cleanup.
	t.Cleanup(func() {
		if e := os.RemoveAll(scratch); e != nil {
			t.Error(e)
		}
	})
	options, e := clickhouse.NativeCLIOptionsForSelectedArtifact(context.Background(), selected.Binary, scratch, 1<<20)
	if e != nil {
		return nil, e
	}
	return clickhouse.NewWithTransfers(parser, clickhouse.NativeFileTransferOptions{SpoolDirectory: scratch, Limits: clickhouse.NativeFileLimits{MaxColumns: 256, MaxRowsPerBlock: 100000, MaxElements: 1000000, MaxAllocationBytes: 16 << 20, MaxBytes: 1 << 20}}, options)
}
