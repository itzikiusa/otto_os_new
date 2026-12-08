//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"encoding/csv"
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

	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
)

// nativeCLIInteropCapture always drains the original pipe. Its diagnostic
// memory has a fixed bound; crossing it is an error, never silent truncation.
type nativeCLIInteropCapture struct {
	bytes.Buffer
	exceeded bool
}

func (b *nativeCLIInteropCapture) Write(p []byte) (int, error) {
	n := len(p)
	remaining := (1 << 20) - b.Len()
	if remaining < n {
		b.exceeded = true
	}
	if remaining > 0 {
		if remaining > n {
			remaining = n
		}
		_, _ = b.Buffer.Write(p[:remaining])
	}
	return n, nil
}

// This gate deliberately exercises the proposed production-owned command
// boundary. It never substitutes HTTP for the native client under test. The
// independent HTTP fixture is used only to create and inspect private tables.
// All credentials are synthetic; a wrong private-file password must fail.
func TestClickHouseBulkNativeClientFormatsInterop(t *testing.T) {
	f := newInterop(t)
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
		t.Fatal("native client artifact is not the root-approved fixture artifact")
	}
	// Outside the harness root deliberately: unproved native leases must retain
	// their private profile even if the server harness later removes its own root.
	scratch, e := os.MkdirTemp("", "otto-native-client-interop-")
	if e != nil {
		t.Fatal(e)
	}
	plans := []*clickhouse.NativeCLIPlan{}
	t.Cleanup(func() {
		// This cleanup deliberately remains on the stack until every same original
		// controller proves joined. Run root qualification with -timeout=0; the
		// harness must not tear down the owned server while this callback is live.
		residue := false
		for i := len(plans) - 1; i >= 0; i-- {
			plan := plans[i]
			for {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				e := plan.Close(ctx)
				cancel()
				if !plan.Joined() {
					t.Logf("retaining original native client controller; join pending: %v", e)
					time.Sleep(100 * time.Millisecond)
					continue
				}
				if e != nil {
					t.Error(e)
					residue = true
				}
				break
			}
		}
		if !residue {
			if e := os.RemoveAll(scratch); e != nil {
				t.Error(e)
			}
		} else {
			t.Logf("native clients joined; retaining diagnostic artifact residue at %s", scratch)
		}
	})
	serial := 0
	run := func(cfg model.Config, query string, input []byte, settings map[string]string) ([]byte, error) {
		serial++
		plan, e := clickhouse.PrepareNativeCLI(scratch, binary, digest, cfg, query, fmt.Sprintf("%s-client-%d", f.owner.Nonce, serial), settings)
		if e != nil {
			return nil, e
		}
		plans = append(plans, plan)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stream, e := plan.Start(ctx)
		if e != nil {
			closeCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			if ce := plan.Close(closeCtx); ce != nil {
				return nil, errors.Join(e, ce)
			}
			return nil, e
		}
		type copyResult struct {
			kind string
			err  error
		}
		done := make(chan copyResult, 3)
		var output, diagnostic nativeCLIInteropCapture
		go func() {
			_, e := io.Copy(stream.Stdin, bytes.NewReader(input))
			done <- copyResult{"stdin", errors.Join(e, stream.Stdin.Close())}
		}()
		go func() { _, e := io.Copy(&output, stream.Stdout); done <- copyResult{"stdout", e} }()
		go func() { _, e := io.Copy(&diagnostic, stream.Stderr); done <- copyResult{"stderr", e} }()
		waitErr := stream.Wait(ctx)
		if waitErr != nil {
			cancel()
		}
		var ioErr error
		for range 3 {
			r := <-done
			if r.err != nil {
				ioErr = errors.Join(ioErr, fmt.Errorf("%s: %w", r.kind, r.err))
			}
		}
		closeCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		closeErr := plan.Close(closeCtx)
		if output.exceeded || diagnostic.exceeded {
			ioErr = errors.Join(ioErr, errors.New("native client fixture diagnostic/output exceeded 1MiB"))
		}
		if waitErr != nil {
			return nil, errors.Join(fmt.Errorf("actual owned client failed: %w; synthetic stderr=%s", waitErr, diagnostic.String()), ioErr, closeErr)
		}
		return append([]byte{}, output.Bytes()...), errors.Join(ioErr, closeErr)
	}
	cfg := f.config("native")
	wrong := cfg
	password := "fixture-only-incorrect-password"
	wrong.Password = &password
	if _, e = run(wrong, "SELECT 1 FORMAT TabSeparated", nil, nil); e == nil {
		t.Fatal("private config-file password was ignored")
	}
	got, e := run(cfg, "SELECT currentUser() FORMAT TabSeparated", nil, nil)
	if e != nil || string(got) != "default\n" {
		t.Fatalf("private config/query files not honored: %q %v", got, e)
	}
	amounts := []string{"0.000000", "0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "1.230000"}
	for _, format := range []string{"CSVWithNames", "JSONEachRow"} {
		t.Run(format, func(t *testing.T) {
			stem := "native_client_" + strings.ToLower(format)
			source, target := stem+"_source", stem+"_target"
			for _, table := range []string{source, target} {
				f.post(t, "CREATE TABLE "+tableName(f.owner.Database, table)+" (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),note String) ENGINE=Memory", nil)
			}
			var payload bytes.Buffer
			if format == "CSVWithNames" {
				writer := csv.NewWriter(&payload)
				if e := writer.Write([]string{"n", "amount", "nullable", "note"}); e != nil {
					t.Fatal(e)
				}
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
				enc := json.NewEncoder(&payload)
				for i, amount := range amounts {
					var nullable any = amount
					if i%2 == 0 {
						nullable = nil
					}
					if e := enc.Encode(map[string]any{"n": i + 1, "amount": amount, "nullable": nullable, "note": "line,β\n" + strconv.Itoa(i)}); e != nil {
						t.Fatal(e)
					}
				}
			}
			insert := func(table string, input []byte) error {
				_, e := run(cfg, "INSERT INTO "+tableName(f.owner.Database, table)+" (n,amount,nullable,note) FORMAT "+format, input, nil)
				return e
			}
			if e := insert(source, payload.Bytes()); e != nil {
				t.Fatalf("actual native client %s import: %v", format, e)
			}
			assertS3InteropRows(t, f, source, amounts)
			exported, e := run(cfg, "SELECT n,amount,nullable,note FROM "+tableName(f.owner.Database, source)+" ORDER BY n FORMAT "+format, nil, map[string]string{"output_format_json_quote_decimals": "1"})
			if e != nil || len(exported) == 0 {
				t.Fatalf("actual native client %s export: %v", format, e)
			}
			if e := insert(target, exported); e != nil {
				t.Fatalf("actual native client %s reimport: %v", format, e)
			}
			assertS3InteropRows(t, f, target, amounts)
			// There is no rollback claim. A parse error, including at the input tail,
			// must fail rather than report a completed transfer.
			if e := insert(target, append(append([]byte{}, payload.Bytes()...), []byte("this-is-not-valid-input\n")...)); e == nil {
				t.Fatal("malformed trailing artifact reported success")
			}
		})
	}
}
