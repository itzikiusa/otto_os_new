//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// Root fixture reserves/owns the secure-port class. No installed/user listener
// or real connection is used. The normal admission hunk stays private until
// this exact actual matrix succeeds; pure selection tests alone are not proof.
func TestClickHouseNativeCLITLSSelectionsInterop(t *testing.T) {
	f := newInterop(t)
	root := required(t, "OTTO_CH_INTEROP_ROOT")
	raw, e := os.ReadFile(filepath.Join(root, "ownership.json"))
	if e != nil {
		t.Fatal(e)
	}
	var owner struct {
		Binary      string            `json:"server_binary"`
		SHA         string            `json:"server_sha256"`
		TLSPort     int               `json:"native_tls_port"`
		Certificate string            `json:"tls_certificate_file"`
		TLSHashes   map[string]string `json:"tls_fixture_sha256"`
	}
	if e = json.Unmarshal(raw, &owner); e != nil {
		t.Fatal(e)
	}
	if !filepath.IsAbs(owner.Binary) || owner.SHA != "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019" || owner.TLSPort%10000 != 9440 || owner.TLSPort == f.owner.NativePort || owner.TLSPort == f.owner.HTTPPort || owner.Certificate != filepath.Join(root, "tls", "server-cert.pem") {
		t.Fatal("inferred TLS requires exact owned secure-port-class fixture")
	}
	cert, e := os.ReadFile(owner.Certificate)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(cert)
	if hex.EncodeToString(sum[:]) != owner.TLSHashes["server-cert.pem"] {
		t.Fatal("owned certificate fixture identity changed")
	}
	ca := string(cert)
	scratch, e := os.MkdirTemp("", "otto-native-tls-selections-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		entries, e := os.ReadDir(scratch)
		if e != nil {
			t.Error(e)
			return
		}
		if len(entries) > 0 {
			t.Errorf("retaining joined diagnostic residue %s", scratch)
			return
		}
		if e := os.RemoveAll(scratch); e != nil {
			t.Error(e)
		}
	})
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: f.owner.SQLWorker, RequestTimeout: 15 * time.Second, IdleTimeout: time.Second, QueueCapacity: 4})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := parser.Close(); e != nil {
			t.Error(e)
		}
	})
	options, e := clickhouse.NativeCLIOptionsForSelectedArtifact(context.Background(), owner.Binary, scratch, 8<<20)
	if e != nil {
		t.Fatal(e)
	}
	driver, e := clickhouse.NewWithTransfers(parser, clickhouse.NativeFileTransferOptions{SpoolDirectory: scratch, Limits: clickhouse.NativeFileLimits{MaxColumns: 256, MaxRowsPerBlock: 100000, MaxElements: 1000000, MaxAllocationBytes: 16 << 20, MaxBytes: 8 << 20}}, options)
	if e != nil {
		t.Fatal(e)
	}
	cfgFor := func(mode dbconfig.TLSMode, profile int, managed bool) model.Config {
		cfg := f.config("native")
		cfg.Port = uint16(owner.TLSPort)
		user, password := fmt.Sprintf("fixture_ro%d", profile), "otto-native-security-fixture-only"
		cfg.User, cfg.Password = &user, &password
		name := "localhost"
		cfg.TLS = dbconfig.TLSConfig{Mode: mode, Verify: true, CACert: &ca, ServerName: &name}
		if mode == dbconfig.Disabled {
			delete(cfg.Params, "transport")
		}
		if managed {
			cfg.Params["__read_only_execution"] = json.RawMessage(`true`)
		}
		return cfg
	}
	decode := func(t *testing.T, format string, data []byte) map[string]string {
		t.Helper()
		if format == "JSONEachRow" {
			var row map[string]string
			if e := json.Unmarshal(bytes.TrimSpace(data), &row); e != nil {
				t.Fatal(e)
			}
			return row
		}
		rows, e := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if e != nil || len(rows) != 2 || len(rows[0]) != len(rows[1]) {
			t.Fatal("native CSV policy oracle", e, string(data))
		}
		out := map[string]string{}
		for i, name := range rows[0] {
			out[name] = rows[1][i]
		}
		return out
	}
	const query = "SELECT toString(getSetting('readonly')) AS mode, timezone() AS timezone, toString(toDecimal64('1.230000',6)) AS amount"
	modes := []struct {
		name string
		mode dbconfig.TLSMode
	}{{"required", dbconfig.Required}, {"preferred", dbconfig.Preferred}, {"inferred", dbconfig.Disabled}}
	for _, selection := range modes {
		for profile := 0; profile <= 2; profile++ {
			for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
				t.Run(fmt.Sprintf("%s/profile%d/%s", selection.name, profile, format), func(t *testing.T) {
					cfg := cfgFor(selection.mode, profile, true)
					defer driver.Close(context.Background(), cfg.CacheKey())
					ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
					defer cancel()
					var output bytes.Buffer
					result, e := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: query, Options: clickhouse.RawOptions{Format: format}}, &output)
					if e != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(output.Len()) {
						t.Fatal("actual TLS selection export", result, e)
					}
					row := decode(t, format, output.Bytes())
					want := "2"
					if profile == 1 {
						want = "1"
					}
					if row["mode"] != want || row["timezone"] != "UTC" || row["amount"] != "1.23" {
						t.Fatal("TLS selection lost source readonly/timezone/decimal", row)
					}
					output.Reset()
					bypassCtx, bypassCancel := context.WithTimeout(context.Background(), 25*time.Second)
					bypass, e := driver.RawExport(bypassCtx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: query + " SETTINGS readonly=0", Options: clickhouse.RawOptions{Format: format}}, &output)
					bypassExpired := bypassCtx.Err() != nil
					bypassCancel()
					if bypassExpired || !nativeCLIReadonlyRejected(e, bypass.Completion, output.Len()) {
						t.Fatal("TLS selection did not prove readonly rejection", bypass, e, output.String())
					}
				})
			}
		}
	}
	amounts := []string{"0.000000", "0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "1.230000"}
	for _, selection := range modes {
		for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
			t.Run(selection.name+"/import/"+format, func(t *testing.T) {
				table := "tls_selection_" + selection.name + "_" + strings.ToLower(format)
				f.post(t, "CREATE TABLE "+tableName(f.owner.Database, table)+" (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),note String) ENGINE=Memory", nil)
				var payload bytes.Buffer
				if format == "CSVWithNames" {
					writer := csv.NewWriter(&payload)
					_ = writer.Write([]string{"n", "amount", "nullable", "note"})
					for i, amount := range amounts {
						nullable := amount
						if i%2 == 0 {
							nullable = `\N`
						}
						if e := writer.Write([]string{strconv.Itoa(i + 1), amount, nullable, "line,β\n" + strconv.Itoa(i)}); e != nil {
							t.Fatal(e)
						}
					}
					writer.Flush()
					if e := writer.Error(); e != nil {
						t.Fatal(e)
					}
				} else {
					writer := json.NewEncoder(&payload)
					for i, amount := range amounts {
						var nullable any = amount
						if i%2 == 0 {
							nullable = nil
						}
						if e := writer.Encode(map[string]any{"n": i + 1, "amount": amount, "nullable": nullable, "note": "line,β\n" + strconv.Itoa(i)}); e != nil {
							t.Fatal(e)
						}
					}
				}
				cfg := cfgFor(selection.mode, 0, false)
				defer driver.Close(context.Background(), cfg.CacheKey())
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				result, e := driver.RawImport(ctx, cfg, clickhouse.RawImportRequest{Database: f.owner.Database, Table: table, Options: clickhouse.RawOptions{Format: format}}, io.NopCloser(bytes.NewReader(payload.Bytes())))
				if e != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(payload.Len()) {
					t.Fatal("actual TLS selection import", result, e)
				}
				assertS3InteropRows(t, f, table, amounts)
			})
		}
	}
	for _, selection := range modes {
		t.Run(selection.name+"/untrusted-no-downgrade", func(t *testing.T) {
			cfg := cfgFor(selection.mode, 0, true)
			cfg.TLS.CACert = nil
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var output bytes.Buffer
			result, e := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: query, Options: clickhouse.RawOptions{Format: "JSONEachRow"}}, &output)
			if e == nil || result.Completion != "" || output.Len() != 0 {
				t.Fatal("untrusted TLS accepted or downgraded", result, e)
			}
		})
	}
	t.Run("preferred-plaintext-peer-no-downgrade", func(t *testing.T) {
		cfg := cfgFor(dbconfig.Preferred, 0, true)
		cfg.Port = uint16(f.owner.NativePort)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var output bytes.Buffer
		result, e := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: query, Options: clickhouse.RawOptions{Format: "JSONEachRow"}}, &output)
		if e == nil || result.Completion != "" || output.Len() != 0 {
			t.Fatal("preferred silently downgraded to plaintext", result, e)
		}
	})
}

// A generic timeout, cancellation, transport error or partial output cannot
// prove that the actual server/CLI enforced the managed readonly barrier.
func TestClickHouseTLSReadonlyPredicateControls(t *testing.T) {
	for _, err := range []error{nil, context.DeadlineExceeded, context.Canceled, fmt.Errorf("readonly context failed: %w", context.DeadlineExceeded), errors.New("dial tcp refused")} {
		if nativeCLIReadonlyRejected(err, "", 0) {
			t.Fatal("unrelated error proved readonly", err)
		}
	}
	for _, err := range []error{errors.New("Code: 164. DB::Exception: Cannot change readonly. (READONLY)"), errors.New("clickhouse native format error: Code: 164. DB::Exception: Cannot modify setting. (READONLY)"), errors.New("clickhouse: raw import is forbidden by read-only execution")} {
		if !nativeCLIReadonlyRejected(err, "", 0) {
			t.Fatal("readonly cause rejected", err)
		}
		if nativeCLIReadonlyRejected(err, "native-end-of-stream", 0) || nativeCLIReadonlyRejected(err, "", 1) {
			t.Fatal("completion/partial data proved readonly")
		}
	}
}
