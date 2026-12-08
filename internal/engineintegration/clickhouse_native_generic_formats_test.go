//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
)

// Actual selected-artifact text/columnar boundary matrix, additive to the
// complete ordinary HTTP Parquet workflow and existing CSV/JSON security tests.
// No fabricated qualification, injected transport, HTTP fallback or cloud I/O.
func TestClickHouseSourceSelectedGenericFormatBoundariesInterop(t *testing.T) {
	f := newInterop(t)
	root := required(t, "OTTO_CH_INTEROP_ROOT")
	raw, err := os.ReadFile(filepath.Join(root, "ownership.json"))
	if err != nil {
		t.Fatal(err)
	}
	var owner struct {
		Binary      string            `json:"server_binary"`
		SHA         string            `json:"server_sha256"`
		TLSPort     int               `json:"native_tls_port"`
		Certificate string            `json:"tls_certificate_file"`
		TLSHashes   map[string]string `json:"tls_fixture_sha256"`
	}
	if err = json.Unmarshal(raw, &owner); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(owner.Binary) || (owner.SHA != "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019" && owner.SHA != "96399ddf8dd9edcfaf2807b901fcda4453059ccc8852546b4e2c49144688a63d") || owner.TLSPort%10000 != 9440 || owner.TLSPort == f.owner.NativePort || owner.TLSPort == f.owner.HTTPPort || owner.Certificate != filepath.Join(root, "tls", "server-cert.pem") {
		t.Fatal("owned selected artifact/TLS identity absent")
	}
	cert, err := os.ReadFile(owner.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(cert)
	if hex.EncodeToString(sum[:]) != owner.TLSHashes["server-cert.pem"] {
		t.Fatal("owned certificate changed")
	}
	ca := string(cert)
	scratch, err := os.MkdirTemp("", "otto-generic-native-formats-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		entries, err := os.ReadDir(scratch)
		if err != nil {
			t.Error(err)
			return
		}
		if len(entries) != 0 {
			t.Errorf("retaining nonempty native owner diagnostics %s", scratch)
			return
		}
		if err := os.Remove(scratch); err != nil {
			t.Error(err)
		}
	})
	parser, err := sqlast.NewClient(sqlast.ClientOptions{Executable: f.owner.SQLWorker, RequestTimeout: 15 * time.Second, IdleTimeout: time.Second, QueueCapacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := parser.Close(); err != nil {
			t.Error(err)
		}
	})
	options, err := clickhouse.NativeCLIOptionsForSelectedArtifact(context.Background(), owner.Binary, scratch, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	if options.SHA256 != owner.SHA {
		t.Fatal("different selected runtime artifact", options.SHA256)
	}
	driver, err := clickhouse.NewWithTransfers(parser, clickhouse.NativeFileTransferOptions{SpoolDirectory: scratch, Limits: clickhouse.NativeFileLimits{MaxColumns: 256, MaxRowsPerBlock: 100000, MaxElements: 1000000, MaxAllocationBytes: 16 << 20, MaxBytes: 8 << 20}}, options)
	if err != nil {
		t.Fatal(err)
	}
	amounts := []string{"0.000000", "0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "1.230000"}
	source := "generic_format_source"
	schema := " (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),note String) ENGINE=Memory"
	f.post(t, "CREATE TABLE "+tableName(f.owner.Database, source)+schema, nil)
	var seed bytes.Buffer
	w := csv.NewWriter(&seed)
	if err := w.Write([]string{"n", "amount", "nullable", "note"}); err != nil {
		t.Fatal(err)
	}
	for i, amount := range amounts {
		nullable := amount
		if i%2 == 0 {
			nullable = `\N`
		}
		if err := w.Write([]string{strconv.Itoa(i + 1), amount, nullable, "line,β\n" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		t.Fatal(err)
	}
	f.post(t, "INSERT INTO "+tableName(f.owner.Database, source)+" FORMAT CSVWithNames", seed.Bytes())
	assertS3InteropRows(t, f, source, amounts)
	query := "SELECT n,amount,nullable,note FROM " + tableName(f.owner.Database, source) + " ORDER BY n"
	makeConfig := func(tls bool, managed bool) model.Config {
		cfg := f.config("native")
		if tls {
			cfg.Port = uint16(owner.TLSPort)
			name := "localhost"
			cfg.TLS = dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: true, CACert: &ca, ServerName: &name}
		}
		user, password := "fixture_ro0", "otto-native-security-fixture-only"
		cfg.User, cfg.Password = &user, &password
		if managed {
			cfg.Params["__read_only_execution"] = json.RawMessage(`true`)
		}
		return cfg
	}
	for _, tls := range []bool{false, true} {
		transport := "tcp"
		if tls {
			transport = "tls"
		}
		for _, format := range []string{"TSVWithNames", "Arrow", "Parquet"} {
			for _, encoding := range []string{"identity", "gzip", "zstd"} {
				t.Run(transport+"/"+format+"/"+encoding, func(t *testing.T) {
					cfg := makeConfig(tls, false)
					defer driver.Close(context.Background(), cfg.CacheKey())
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					var output bytes.Buffer
					result, err := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: query, Options: clickhouse.RawOptions{Format: format, OutputEncoding: encoding}}, &output)
					if err != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(output.Len()) || output.Len() == 0 {
						t.Fatal("actual generic export did not finish", result, err)
					}
					decoded := nativeCLIAppDecode(t, output.Bytes(), encoding)
					switch format {
					case "TSVWithNames":
						if !bytes.HasPrefix(decoded, []byte("n\tamount\tnullable\tnote\n")) {
							t.Fatal("not actual TSVWithNames")
						}
					case "Arrow":
						if len(decoded) < 12 || string(decoded[:6]) != "ARROW1" || string(decoded[len(decoded)-6:]) != "ARROW1" {
							t.Fatal("not a complete Arrow file")
						}
					case "Parquet":
						if len(decoded) < 8 || string(decoded[:4]) != "PAR1" || string(decoded[len(decoded)-4:]) != "PAR1" {
							t.Fatal("not a complete Parquet file")
						}
					}
					target := "generic_" + transport + "_" + strings.ToLower(format) + "_" + encoding
					f.post(t, "CREATE TABLE "+tableName(f.owner.Database, target)+schema, nil)
					imported, err := driver.RawImport(ctx, cfg, clickhouse.RawImportRequest{Database: f.owner.Database, Table: target, Options: clickhouse.RawOptions{Format: format, InputEncoding: encoding}}, io.NopCloser(bytes.NewReader(output.Bytes())))
					if err != nil || imported.Completion != "native-end-of-stream" || imported.Bytes == nil || *imported.Bytes != uint64(output.Len()) {
						t.Fatal("actual generic import did not verify EOF", imported, err)
					}
					assertS3InteropRows(t, f, target, amounts)
				})
			}
			t.Run(transport+"/"+format+"/managed-readonly", func(t *testing.T) {
				cfg := makeConfig(tls, true)
				defer driver.Close(context.Background(), cfg.CacheKey())
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				var output bytes.Buffer
				policyQuery := "SELECT toUInt8(getSetting('readonly')) AS mode"
				result, err := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: policyQuery, Options: clickhouse.RawOptions{Format: format}}, &output)
				if err != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(output.Len()) {
					t.Fatal("managed generic export", result, err)
				}
				// Decode the real text/columnar file with the real server, not a JSON-only
				// oracle or format-specific fake. This independently proves readonly=2.
				policyTable := "generic_policy_" + transport + "_" + strings.ToLower(format)
				f.post(t, "CREATE TABLE "+tableName(f.owner.Database, policyTable)+" (mode UInt8) ENGINE=Memory", nil)
				writer := makeConfig(tls, false)
				defer driver.Close(context.Background(), writer.CacheKey())
				imported, err := driver.RawImport(ctx, writer, clickhouse.RawImportRequest{Database: f.owner.Database, Table: policyTable, Options: clickhouse.RawOptions{Format: format}}, io.NopCloser(bytes.NewReader(output.Bytes())))
				if err != nil || imported.Completion != "native-end-of-stream" {
					t.Fatal("policy artifact real reimport", imported, err)
				}
				if got := string(f.post(t, "SELECT mode FROM "+tableName(f.owner.Database, policyTable)+" FORMAT TSV", nil)); got != "2\n" {
					t.Fatal("managed readonly changed", got)
				}
				output.Reset()
				bypass, err := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: policyQuery + " SETTINGS readonly=0", Options: clickhouse.RawOptions{Format: format}}, &output)
				if !nativeCLIReadonlyRejected(err, bypass.Completion, output.Len()) {
					t.Fatal("generic format bypassed readonly", bypass, err)
				}
				denied, err := driver.RawImport(ctx, cfg, clickhouse.RawImportRequest{Database: f.owner.Database, Table: policyTable, Options: clickhouse.RawOptions{Format: format}}, io.NopCloser(strings.NewReader("must never be sent")))
				if !nativeCLIReadonlyRejected(err, denied.Completion, 0) {
					t.Fatal("generic format bypassed import readonly", denied, err)
				}
			})
		}
	}
	t.Logf("source-selected generic boundary matrix artifact_sha=%s TCP/TLS x TSVWithNames/Arrow/Parquet x identity/gzip/zstd; exact Decimal18,6/null/UTF8 and managed readonly", owner.SHA)
}
