//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/sqlast"
)

// Root-only qualification of actual public RawImport/RawExport/RawCapabilities,
// not merely direct CLI execution. The root runner must use -timeout=0 and retain
// this original test stack until adapter-owned native children positively join.
func TestClickHouseBulkNativeClientDriverInterop(t *testing.T) {
	f := newInterop(t)
	ctx := context.Background()
	raw, e := os.ReadFile(filepath.Join(required(t, "OTTO_CH_INTEROP_ROOT"), "ownership.json"))
	if e != nil {
		t.Fatal(e)
	}
	var artifact struct {
		Path string `json:"server_binary"`
		SHA  string `json:"server_sha256"`
	}
	if e = json.Unmarshal(raw, &artifact); e != nil {
		t.Fatal(e)
	}
	const binary = "/Users/otto-dev/Library/Application Support/Otto/bin/clickhouse"
	const digest = "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019"
	if artifact.Path != binary || artifact.SHA != digest {
		t.Fatal("root-selected actual artifact identity mismatch")
	}
	scratch, e := os.MkdirTemp("", "otto-native-client-driver-")
	if e != nil {
		t.Fatal(e)
	}
	// Cleanup cannot run before a Raw operation returns; adapter retains and joins
	// every original plan on that same operation stack even after cancellation.
	t.Cleanup(func() {
		if e := os.RemoveAll(scratch); e != nil {
			t.Error(e)
		}
	})
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: required(t, "OTTO_CH_INTEROP_SQL_WORKER"), RequestTimeout: 15 * time.Second, IdleTimeout: time.Second, QueueCapacity: 4})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := parser.Close(); e != nil {
			t.Error(e)
		}
	})
	driver, e := clickhouse.NewWithTransfers(parser, clickhouse.NativeFileTransferOptions{SpoolDirectory: scratch, Limits: clickhouse.NativeFileLimits{MaxColumns: 256, MaxRowsPerBlock: 100000, MaxElements: 1000000, MaxAllocationBytes: 16 << 20, MaxBytes: 8 << 20}}, clickhouse.NativeCLITransferOptions{Binary: binary, SHA256: digest, SpoolDirectory: scratch, MaxArtifactBytes: 8 << 20, MaxDecodedBytes: 16 << 20, QualifiedFormats: []clickhouse.FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}, {Name: "JSONEachRow", Input: true, Output: true}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { driver.Close(ctx, f.config("native").CacheKey()) })
	caps, e := driver.RawCapabilities(ctx, f.config("native"))
	if e != nil {
		t.Fatal(e)
	}
	if !caps.Import || !caps.Export || caps.Transport != "native" {
		t.Fatal("actual native transfer capabilities missing", caps)
	}
	for _, name := range []string{"CSVWithNames", "JSONEachRow"} {
		found := false
		for _, format := range caps.FileFormats {
			if format.Name == name {
				found = format.Input && format.Output && strings.Join(format.InputEncodings, ",") == "identity,gzip,zstd" && strings.Join(format.OutputEncodings, ",") == "identity,gzip,zstd"
			}
		}
		if !found {
			t.Fatal("qualified format/encoding directions unavailable", name, caps)
		}
	}
	amounts := []string{"0.000000", "0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "1.230000"}
	source := "native_client_driver_source"
	schema := " (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),note String) ENGINE=Memory"
	f.post(t, "CREATE TABLE "+tableName(f.owner.Database, source)+schema, nil)
	var seed bytes.Buffer
	encoder := json.NewEncoder(&seed)
	for i, amount := range amounts {
		var nullable any = amount
		if i%2 == 0 {
			nullable = nil
		}
		if e := encoder.Encode(map[string]any{"n": i + 1, "amount": amount, "nullable": nullable, "note": "line,β\n" + strconv.Itoa(i)}); e != nil {
			t.Fatal(e)
		}
	}
	f.post(t, "INSERT INTO "+tableName(f.owner.Database, source)+" FORMAT JSONEachRow", seed.Bytes())
	for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
		for _, encoding := range []string{"identity", "gzip", "zstd"} {
			t.Run(format+"/"+encoding, func(t *testing.T) {
				target := "native_driver_" + strings.ToLower(format) + "_" + encoding
				f.post(t, "CREATE TABLE "+tableName(f.owner.Database, target)+schema, nil)
				id := fmt.Sprintf("%s-driver-%s-%s", f.owner.Nonce, format, encoding)
				var exported bytes.Buffer
				out, e := driver.RawExport(ctx, f.config("native"), clickhouse.RawExportRequest{Database: f.owner.Database, Statement: "SELECT n,amount,nullable,note FROM " + tableName(f.owner.Database, source) + " ORDER BY n", Options: clickhouse.RawOptions{Format: format, OutputEncoding: encoding, QueryID: id + "-export", Settings: map[string]string{"output_format_json_quote_decimals": "1"}}}, &exported)
				if e != nil || out.Completion != "native-end-of-stream" || out.QueryID != id+"-export" || out.Bytes == nil || *out.Bytes != uint64(exported.Len()) {
					t.Fatal("actual native driver export", out, e)
				}
				imported, e := driver.RawImport(ctx, f.config("native"), clickhouse.RawImportRequest{Database: f.owner.Database, Table: target, Columns: []string{"n", "amount", "nullable", "note"}, Options: clickhouse.RawOptions{Format: format, InputEncoding: encoding, QueryID: id + "-import"}}, io.NopCloser(bytes.NewReader(exported.Bytes())))
				if e != nil || imported.Completion != "native-end-of-stream" || imported.QueryID != id+"-import" || imported.Bytes == nil || *imported.Bytes != uint64(exported.Len()) {
					t.Fatal("actual native driver import", imported, e)
				}
				assertS3InteropRows(t, f, target, amounts)
				if encoding == "identity" {
					malformed := append(append([]byte{}, exported.Bytes()...), []byte("not-valid-input\n")...)
					failed, e := driver.RawImport(ctx, f.config("native"), clickhouse.RawImportRequest{Database: f.owner.Database, Table: target, Options: clickhouse.RawOptions{Format: format, QueryID: id + "-late-error"}}, io.NopCloser(bytes.NewReader(malformed)))
					if e == nil || failed.Completion != "" {
						t.Fatal("late malformed input reported completion", failed, e)
					}
				}
			})
		}
	}
}
