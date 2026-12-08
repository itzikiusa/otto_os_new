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
	"strings"
	"testing"
	"time"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
)

// This qualifier uses real public RawExport/RawImport and the retained actual
// client artifact. HTTP is restricted to fixture setup and cancellation-barrier
// observation; it never substitutes for native result/policy assertions.
func TestClickHouseNativeCLISecurityInterop(t *testing.T) {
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
		Profiles    []int             `json:"security_profiles"`
	}
	if err = json.Unmarshal(raw, &owner); err != nil {
		t.Fatal(err)
	}
	const binary = "/Users/otto-dev/Library/Application Support/Otto/bin/clickhouse"
	const digest = "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019"
	if owner.Binary != binary || owner.SHA != digest || owner.TLSPort < 1 || owner.TLSPort > 65535 || owner.TLSPort == f.owner.NativePort || owner.TLSPort == f.owner.HTTPPort || fmt.Sprint(owner.Profiles) != "[0 1 2]" {
		t.Fatal("owned security fixture identity mismatch")
	}
	certificate, err := os.ReadFile(owner.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(certificate)
	if owner.Certificate != filepath.Join(root, "tls", "server-cert.pem") || hex.EncodeToString(sum[:]) != owner.TLSHashes["server-cert.pem"] {
		t.Fatal("explicit public certificate fixture changed")
	}
	ca := string(certificate)
	scratch, err := os.MkdirTemp("", "otto-native-security-driver-")
	if err != nil {
		t.Fatal(err)
	}
	retainScratch := false
	t.Cleanup(func() {
		if retainScratch {
			t.Logf("native controllers joined; retaining private cleanup diagnostics at %s", scratch)
			return
		}
		if err := os.RemoveAll(scratch); err != nil {
			t.Error(err)
		}
	})
	parser, err := sqlast.NewClient(sqlast.ClientOptions{Executable: required(t, "OTTO_CH_INTEROP_SQL_WORKER"), RequestTimeout: 15 * time.Second, IdleTimeout: time.Second, QueueCapacity: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := parser.Close(); err != nil {
			t.Error(err)
		}
	})
	driver, err := clickhouse.NewWithTransfers(parser, clickhouse.NativeFileTransferOptions{SpoolDirectory: scratch, Limits: clickhouse.NativeFileLimits{MaxColumns: 256, MaxRowsPerBlock: 100000, MaxElements: 1000000, MaxAllocationBytes: 16 << 20, MaxBytes: 8 << 20}}, clickhouse.NativeCLITransferOptions{Binary: binary, SHA256: digest, SpoolDirectory: scratch, MaxArtifactBytes: 8 << 20, MaxDecodedBytes: 16 << 20, QualifiedFormats: []clickhouse.FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}, {Name: "JSONEachRow", Input: true, Output: true}}, TLSQualified: true, ManagedReadonlyQualified: true})
	if err != nil {
		t.Fatal(err)
	}
	configs := []model.Config{}
	t.Cleanup(func() {
		for _, cfg := range configs {
			driver.Close(context.Background(), cfg.CacheKey())
		}
	})
	serial := 0
	export := func(ctx context.Context, cfg model.Config, sql, format string) ([]byte, clickhouse.RawResult, error) {
		serial++
		configs = append(configs, cfg)
		id := fmt.Sprintf("%s-security-%d", f.owner.Nonce, serial)
		var output bytes.Buffer
		result, err := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: sql, Options: clickhouse.RawOptions{Format: format, QueryID: id, Settings: map[string]string{"output_format_json_quote_decimals": "1"}}}, &output)
		return append([]byte(nil), output.Bytes()...), result, err
	}
	decode := func(t *testing.T, format string, data []byte) map[string]string {
		t.Helper()
		if format == "CSVWithNames" {
			rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
			if err != nil || len(rows) != 2 || len(rows[0]) != len(rows[1]) {
				t.Fatalf("actual native CSV rows: %q %v", data, err)
			}
			out := map[string]string{}
			for i, k := range rows[0] {
				out[k] = rows[1][i]
			}
			return out
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		var row map[string]any
		if err := dec.Decode(&row); err != nil {
			t.Fatalf("actual native JSON: %q %v", data, err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			t.Fatal("unexpected extra native rows", err)
		}
		out := map[string]string{}
		for k, v := range row {
			out[k] = fmt.Sprint(v)
		}
		return out
	}
	assertEmptySpool := func(t *testing.T) {
		t.Helper()
		entries, err := os.ReadDir(scratch)
		if err != nil || len(entries) != 0 {
			t.Fatal("original transfer/TLS owner did not clean private spool after return", len(entries), err)
		}
	}
	profileCfg := func(mode int, managed, secure bool) model.Config {
		cfg := f.config("native")
		user, password := fmt.Sprintf("fixture_ro%d", mode), "otto-native-security-fixture-only"
		cfg.User = &user
		cfg.Password = &password
		if managed {
			cfg.Params["__read_only_execution"] = json.RawMessage("true")
		}
		if secure {
			cfg.Port = uint16(owner.TLSPort)
			name := "localhost"
			cfg.TLS = dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: true, CACert: &ca, ServerName: &name}
		}
		return cfg
	}
	const policySQL = "SELECT toString(getSetting('readonly')) AS mode, timezone() AS timezone, toString(toDecimal64('1.230000',6)) AS amount"
	for _, secure := range []bool{false, true} {
		for _, mode := range []int{0, 1, 2} {
			for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
				t.Run(fmt.Sprintf("profile%d/tls%t/%s", mode, secure, format), func(t *testing.T) {
					cfg := profileCfg(mode, true, secure)
					ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
					defer cancel()
					data, result, err := export(ctx, cfg, policySQL, format)
					if err != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(len(data)) {
						t.Fatal("actual managed native export", result, err)
					}
					row := decode(t, format, data)
					want := "2"
					if mode == 1 {
						want = "1"
					}
					if row["mode"] != want || row["timezone"] != "UTC" || row["amount"] != "1.23" {
						t.Fatal("managed mode/timezone/decimal policy mismatch", row)
					}
					assertEmptySpool(t)
					// The source configures a server SESSION guard, so a client-side SQL
					// SETTINGS merge must never strip protection before the actual query.
					bypassCtx, bypassCancel := context.WithTimeout(context.Background(), 25*time.Second)
					bypass, result, bypassErr := export(bypassCtx, cfg, policySQL+" SETTINGS readonly=0", format)
					bypassExpired := bypassCtx.Err() != nil
					bypassCancel()
					if bypassExpired || !nativeCLIReadonlyRejected(bypassErr, result.Completion, len(bypass)) {
						t.Fatal("SQL SETTINGS did not prove actual readonly cause", bypassErr)
					}
					if bypassErr == nil || result.Completion != "" {
						t.Fatalf("managed readonly was downgraded by SQL SETTINGS: result=%+v body=%q err=%v", result, bypass, bypassErr)
					}
					if !strings.Contains(strings.ToLower(bypassErr.Error()), "readonly") && !strings.Contains(strings.ToLower(bypassErr.Error()), "read-only") && !strings.Contains(bypassErr.Error(), "164") {
						t.Fatal("SQL SETTINGS failure did not prove readonly rejection", bypassErr)
					}
					assertEmptySpool(t)
				})
			}
		}
	}
	t.Run("unmanaged-profile0-control", func(t *testing.T) {
		data, result, err := export(context.Background(), profileCfg(0, false, false), policySQL, "JSONEachRow")
		if err != nil || result.Completion != "native-end-of-stream" {
			t.Fatal(result, err)
		}
		if decode(t, "JSONEachRow", data)["mode"] != "0" {
			t.Fatal("fixture mutable profile is not actually mutable")
		}

		data, result, err = export(context.Background(), profileCfg(0, false, false), policySQL+" SETTINGS readonly=0", "JSONEachRow")
		if err != nil || result.Completion != "native-end-of-stream" || decode(t, "JSONEachRow", data)["mode"] != "0" {
			t.Fatal("SQL SETTINGS override positive source control failed", result, err)
		}
		assertEmptySpool(t)
	})
	t.Run("managed-writes-rejected", func(t *testing.T) {
		table := "native_security_write_guard"
		f.post(t, "CREATE TABLE "+tableName(f.owner.Database, table)+" (n UInt32) ENGINE=Memory", nil)

		control, err := driver.RawImport(context.Background(), profileCfg(0, false, true), clickhouse.RawImportRequest{Database: f.owner.Database, Table: table, Options: clickhouse.RawOptions{Format: "JSONEachRow", QueryID: f.owner.Nonce + "-writecontrol"}}, io.NopCloser(strings.NewReader("{\"n\":1}\n")))
		if err != nil || control.Completion != "native-end-of-stream" {
			t.Fatal("valid native input write control failed", control, err)
		}
		for _, mode := range []int{0, 1, 2} {
			cfg := profileCfg(mode, true, true)
			serial++
			result, err := driver.RawImport(context.Background(), cfg, clickhouse.RawImportRequest{Database: f.owner.Database, Table: table, Options: clickhouse.RawOptions{Format: "JSONEachRow", QueryID: fmt.Sprintf("%s-rejectwrite-%d", f.owner.Nonce, serial)}}, io.NopCloser(strings.NewReader("{\"n\":1}\n")))
			if err == nil || result.Completion != "" {
				t.Fatal("managed write completed", mode, result, err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "readonly") && !strings.Contains(strings.ToLower(err.Error()), "read-only") && !strings.Contains(err.Error(), "164") {
				t.Fatal("write failure did not prove readonly rejection", err)
			}
			if !nativeCLIReadonlyRejected(err, result.Completion, 0) {
				t.Fatal("write did not prove actual readonly policy cause", err)
			}
			assertEmptySpool(t)
		}
	})
	t.Run("caller-setting-control-rejected", func(t *testing.T) {
		var output bytes.Buffer
		result, err := driver.RawExport(context.Background(), profileCfg(0, true, true), clickhouse.RawExportRequest{Database: f.owner.Database, Statement: policySQL, Options: clickhouse.RawOptions{Format: "JSONEachRow", Settings: map[string]string{"readonly": "0"}}}, &output)
		if err == nil || result.Completion != "" || output.Len() != 0 {
			t.Fatal("caller readonly authority accepted", result, err)
		}
		assertEmptySpool(t)
	})
	t.Run("readonly1-timezone-mismatch-rejected", func(t *testing.T) {
		cfg := profileCfg(1, true, true)
		cfg.Params["timezone"] = json.RawMessage(`"Europe/Berlin"`)
		_, result, err := export(context.Background(), cfg, policySQL, "JSONEachRow")
		if err == nil || result.Completion != "" {
			t.Fatal("readonly1 mismatched timezone accepted", result, err)
		}
		assertEmptySpool(t)
	})
	for _, name := range []string{"custom-ca-and-name", "untrusted-ca-rejected", "wrong-name-rejected", "tunnel-name", "explicit-name-overrides-tunnel", "verify-false", "client-certificate-fields"} {
		t.Run("TLS/"+name, func(t *testing.T) {
			cfg := profileCfg(0, true, true)
			fail := false
			switch name {
			case "untrusted-ca-rejected":
				cfg.TLS.CACert = nil
				fail = true
			case "wrong-name-rejected":
				wrong := "wrong.example.test"
				cfg.TLS.ServerName = &wrong
				fail = true
			case "tunnel-name":
				cfg.TLS.ServerName = nil
				cfg.Params["__tunnel_host"] = json.RawMessage(`"localhost"`)
			case "explicit-name-overrides-tunnel":
				cfg.Params["__tunnel_host"] = json.RawMessage(`"wrong.example.test"`)
			case "verify-false":
				cfg.TLS.Verify = false
				cfg.TLS.CACert = nil
				wrong := "wrong.example.test"
				cfg.TLS.ServerName = &wrong
			case "client-certificate-fields":
				key, err := os.ReadFile(filepath.Join(root, "tls", "server-key.pem"))
				if err != nil {
					t.Fatal(err)
				}
				text := string(key)
				cfg.TLS.ClientCert = &ca
				cfg.TLS.ClientKey = &text
			}
			data, result, err := export(context.Background(), cfg, policySQL, "JSONEachRow")
			if fail {
				if err == nil || result.Completion != "" || len(data) != 0 {
					t.Fatal("TLS negative case accepted", result, err)
				}
			} else {
				if err != nil || result.Completion != "native-end-of-stream" {
					t.Fatal("actual TLS native export failed", result, err)
				}
				if decode(t, "JSONEachRow", data)["mode"] != "2" {
					t.Fatal("TLS path lost readonly guard")
				}
			}
			assertEmptySpool(t)
		})
	}
	t.Run("TLS-relay-direct-negative-root-cause", func(t *testing.T) {
		for _, name := range []string{"missing-ca", "wrong-name"} {
			t.Run(name, func(t *testing.T) {
				cfg := profileCfg(0, false, true)
				if name == "missing-ca" {
					cfg.TLS.CACert = nil
				} else {
					wrong := "wrong.example.test"
					cfg.TLS.ServerName = &wrong
				}
				plan, err := clickhouse.PrepareNativeCLI(scratch, binary, digest, cfg, "SELECT 1 FORMAT TabSeparated", f.owner.Nonce+"-tlsnegative-"+name, nil)
				if err != nil {
					t.Fatal("source-valid negative TLS config did not reach owned relay", err)
				}
				// Retain the same original plan until all its startup/callback/relay workers
				// join, even if an assertion fails. No replacement process/owner is created.
				defer func() {
					reportedPending := false
					for {
						waiter, stop := context.WithTimeout(context.Background(), 10*time.Second)
						closeErr := plan.Close(waiter)
						stop()
						if !plan.Joined() {
							if !reportedPending {
								t.Logf("retaining original native TLS controller; join pending: %v", closeErr)
								reportedPending = true
							}
							time.Sleep(100 * time.Millisecond)
							continue
						}
						if closeErr != nil {
							retainScratch = true
							t.Error(closeErr)
						}
						return
					}
				}()
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				stream, err := plan.Start(ctx)
				if err == nil || stream != nil {
					t.Fatal("native TLS relay accepted invalid server trust/name", name)
				}
				if !strings.Contains(strings.ToLower(err.Error()), "certificate") {
					t.Fatal("original TLS verification cause lost", err)
				}
				closeCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
				closeErr := plan.Close(closeCtx)
				stop()
				if closeErr != nil || !plan.Joined() {
					t.Fatal("failed TLS relay did not join", closeErr)
				}
				assertEmptySpool(t)
			})
		}
	})

	t.Run("TLS-cancel-joins-original-owners", func(t *testing.T) {
		cfg := profileCfg(0, true, true)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		id := f.owner.Nonce + "-security-cancel"
		type outcome struct {
			result clickhouse.RawResult
			err    error
		}
		done := make(chan struct{})
		var out outcome
		go func() {
			var dst bytes.Buffer
			out.result, out.err = driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: "SELECT sleepEachRow(0.1) FROM numbers(100)", Options: clickhouse.RawOptions{Format: "JSONEachRow", QueryID: id}}, &dst)
			close(done)
		}()
		// Registered after spawn, so no test failure can release its original stack
		// or fixture before the original public Driver operation proves all joins.
		defer func() { cancel(); <-done }()
		started := false
		deadline := time.Now().Add(15 * time.Second)
		for !started && time.Now().Before(deadline) {
			select {
			case <-done:
				t.Fatal("native cancellation target returned before barrier", out.err)
			default:
			}
			count := f.post(t, "SELECT count() FROM system.processes WHERE query_id='"+id+"' FORMAT TabSeparated", nil)
			started = strings.TrimSpace(string(count)) == "1"
			if !started {
				time.Sleep(10 * time.Millisecond)
			}
		}
		cancel()
		<-done
		if !started {
			t.Fatal("actual native target never reached server execution")
		}
		if out.err == nil || out.result.Completion != "" {
			t.Fatal("cancelled native transfer reported success", out.result, out.err)
		}
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatal("caller cancellation missing")
		}
		assertEmptySpool(t)
	})
	t.Run("readonly1-default0-explicit-and-default-options", func(t *testing.T) {
		for _, secure := range []bool{false, true} {
			for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
				t.Run(fmt.Sprintf("tls%t/%s", secure, format), func(t *testing.T) {
					cfg := profileCfg(1, true, secure)
					user := "fixture_ro1_default0"
					cfg.User = &user
					configs = append(configs, cfg)
					serial++
					id := fmt.Sprintf("%s-default0-%d", f.owner.Nonce, serial)
					var output bytes.Buffer
					ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
					defer cancel()
					result, err := driver.RawExport(ctx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: policySQL, Options: clickhouse.RawOptions{Format: format, QueryID: id + "-default"}}, &output)
					if err != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(output.Len()) {
						t.Fatal("readonly1 default format export failed", result, err)
					}
					row := decode(t, format, output.Bytes())
					if row["mode"] != "1" || row["timezone"] != "UTC" || row["amount"] != "1.23" {
						t.Fatal("default readonly1 policy/timezone/decimal mismatch", row)
					}
					assertEmptySpool(t)
					// An explicit change from a readonly1 profile's quoteDecimals0 to1 must
					// remain rejected. Production must never silently drop caller options.
					output.Reset()
					rejectedCtx, rejectedCancel := context.WithTimeout(context.Background(), 25*time.Second)
					rejected, settingErr := driver.RawExport(rejectedCtx, cfg, clickhouse.RawExportRequest{Database: f.owner.Database, Statement: policySQL, Options: clickhouse.RawOptions{Format: format, QueryID: id + "-explicit1", Settings: map[string]string{"output_format_json_quote_decimals": "1"}}}, &output)
					rejectedExpired := rejectedCtx.Err() != nil
					rejectedCancel()
					if rejectedExpired || !nativeCLIReadonlyRejected(settingErr, rejected.Completion, output.Len()) {
						t.Fatal("explicit setting did not prove actual readonly cause", settingErr)
					}
					if settingErr == nil || rejected.Completion != "" || output.Len() != 0 {
						t.Fatal("readonly1 caller explicit setting was ignored or allowed", rejected, settingErr)
					}
					if !strings.Contains(settingErr.Error(), "164") || !strings.Contains(settingErr.Error(), "output_format_json_quote_decimals") {
						t.Fatal("unrelated error cannot prove explicit setting rejection", settingErr)
					}
					assertEmptySpool(t)
				})
			}
		}
	})
}
