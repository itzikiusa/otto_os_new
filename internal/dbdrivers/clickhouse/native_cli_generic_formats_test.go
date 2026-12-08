package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

// The selector verifier is simulated here; no binary executes. Golden catalogs
// are independent, observed artifact fixtures, not a claimed runtime matrix.
func selectedCatalogAdapter(t *testing.T, sha string) *nativeCLITransfers {
	t.Helper()
	dir, _, link := registrySymlink(t)
	options, err := nativeCLIOptionsForSelection(context.Background(), link, dir, 1<<20, func(_ context.Context, _ string, expected string) error {
		if expected != sha {
			return errors.New("not selected")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := newNativeCLITransfers(options)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func TestSelectedNativeCLIGenericCatalogDirections(t *testing.T) {
	for _, item := range []struct {
		name, sha string
		newest    bool
	}{{"26.7", registryOldSHA, false}, {"26.10", registryNewSHA, true}} {
		t.Run(item.name, func(t *testing.T) {
			adapter := selectedCatalogAdapter(t, item.sha)
			golden := registryGolden(t, item.newest)
			expected := []FormatInfo{}
			for _, f := range golden {
				if f.Name != "Native" {
					expected = append(expected, f)
				}
			}
			driver := &Driver{nativeCLI: adapter}
			got := driver.nativeCLICapabilities(nativeCLIUnitConfig(), golden)
			values := []FormatInfo{}
			for _, f := range got.FileFormats {
				values = append(values, FormatInfo{Name: f.Name, Input: f.Input, Output: f.Output})
				for _, side := range []struct {
					allowed   bool
					encodings []string
				}{{f.Input, f.InputEncodings}, {f.Output, f.OutputEncodings}} {
					want := []string{}
					if side.allowed {
						want = []string{"identity", "gzip", "zstd"}
					}
					if !reflect.DeepEqual(side.encodings, want) {
						t.Fatal("direction encoding mismatch", f)
					}
				}
				if !f.Settings {
					t.Fatal("generic format settings missing", f)
				}
			}
			if !reflect.DeepEqual(registrySorted(values), registrySorted(expected)) {
				t.Fatalf("generic selected catalog lost or invented directions: got%v want%v", values, expected)
			}
			// Every advertised input/output is actually selectable, opposite-only
			// directions are refused, and format-name case remains caller-friendly.
			adapter.discover = func(context.Context, model.Config) ([]FormatInfo, error) { return golden, nil }
			for _, f := range expected {
				for _, input := range []bool{true, false} {
					allowed := f.Output
					if input {
						allowed = f.Input
					}
					name, err := driver.nativeCLISelectedFormat(context.Background(), nativeCLIUnitConfig(), strings.ToLower(f.Name), input)
					if allowed && (err != nil || name != f.Name) || !allowed && err == nil {
						t.Fatal("selection disagrees with actual direction", f, input, name, err)
					}
				}
			}
			// Missing local names, zero directions and server-only names never become
			// advertised; remote restrictions take precedence over local support.
			remote := []FormatInfo{{Name: "Parquet", Input: true}, {Name: "Arrow", Output: true}, {Name: "CSVWithNames"}, {Name: "RemoteOnly", Input: true, Output: true}}
			got = driver.nativeCLICapabilities(nativeCLIUnitConfig(), remote)
			values = nil
			for _, f := range got.FileFormats {
				values = append(values, FormatInfo{Name: f.Name, Input: f.Input, Output: f.Output})
			}
			want := []FormatInfo{{Name: "Arrow", Output: true}, {Name: "Parquet", Input: true}}
			if !reflect.DeepEqual(registrySorted(values), want) {
				t.Fatal("remote/local direction intersection widened", values)
			}
			if got := driver.nativeCLICapabilities(nativeCLIUnitConfig(), nil); len(got.FileFormats) != 0 || got.Import || got.Export {
				t.Fatal("empty server catalog fabricated capabilities", got)
			}
			adapter.discover = func(context.Context, model.Config) ([]FormatInfo, error) { return remote, nil }
			for _, request := range []struct {
				name  string
				input bool
			}{{"Parquet", false}, {"Arrow", true}, {"RemoteOnly", true}, {"Parquet;SELECT", true}, {"CSVWithNames", false}} {
				if _, err := driver.nativeCLISelectedFormat(context.Background(), nativeCLIUnitConfig(), request.name, request.input); err == nil {
					t.Fatal("unsupported request selected", request)
				}
			}
		})
	}
}

func TestSelectedNativeCLIGenericPreservesNativeCodecAndSecurityGates(t *testing.T) {
	adapter := selectedCatalogAdapter(t, registryNewSHA)
	remote := []FormatInfo{{Name: "Native", Input: true, Output: true}, {Name: "Parquet", Input: true, Output: true}}
	// Generic file formats must not silently move Native onto the CLI, widen
	// its identity/settings contract, or authorize the CLI without a codec.
	driver := &Driver{nativeCLI: adapter, nativeFiles: &NativeFileTransferOptions{}}
	caps := driver.nativeCLICapabilities(nativeCLIUnitConfig(), remote)
	if len(caps.FileFormats) != 2 || !caps.NativeFormats {
		t.Fatal(caps)
	}
	for _, f := range caps.FileFormats {
		if f.Name == "Native" && (f.Settings || strings.Join(f.InputEncodings, ",") != "identity" || strings.Join(f.OutputEncodings, ",") != "identity") {
			t.Fatal("Native codec contract widened", f)
		}
	}
	adapter.discover = func(context.Context, model.Config) ([]FormatInfo, error) { return remote, nil }
	if _, err := driver.nativeCLISelectedFormat(context.Background(), nativeCLIUnitConfig(), "Native", true); err == nil {
		t.Fatal("codec capability authorized CLI Native")
	}
	cliOnly := &Driver{nativeCLI: adapter}
	cfg := nativeCLIUnitConfig()
	cfg.TLS.Mode = dbconfig.Required
	cfg.TLS.Verify = true
	if got := cliOnly.nativeCLICapabilities(cfg, remote); len(got.FileFormats) != 1 {
		t.Fatal("TLS positive eligibility control absent", got)
	}
	adapter.options.TLSQualified = false
	if got := cliOnly.nativeCLICapabilities(cfg, remote); len(got.FileFormats) != 0 {
		t.Fatal("generic catalog bypassed TLS gate", got)
	}
	cfg.TLS.Mode = dbconfig.Disabled
	cfg.Port = 19440
	adapter.options.TLSQualified = true
	if got := cliOnly.nativeCLICapabilities(cfg, remote); len(got.FileFormats) != 1 {
		t.Fatal("inferred TLS positive eligibility control absent", got)
	}
	adapter.options.TLSQualified = false
	if got := cliOnly.nativeCLICapabilities(cfg, remote); len(got.FileFormats) != 0 {
		t.Fatal("generic catalog bypassed inferred TLS gate", got)
	}
	cfg = nativeCLIUnitConfig()
	cfg.Params = map[string]json.RawMessage{"__read_only_execution": json.RawMessage(`true`)}
	if got := cliOnly.nativeCLICapabilities(cfg, remote); len(got.FileFormats) != 1 {
		t.Fatal("managed-readonly positive eligibility control absent", got)
	}
	adapter.options.ManagedReadonlyQualified = false
	if got := cliOnly.nativeCLICapabilities(cfg, remote); len(got.FileFormats) != 0 {
		t.Fatal("generic catalog bypassed managed-readonly gate", got)
	}
	if _, err := cliOnly.nativeCLISelectedFormat(context.Background(), cfg, "Parquet", false); err == nil {
		t.Fatal("selection bypassed security eligibility")
	}
}
