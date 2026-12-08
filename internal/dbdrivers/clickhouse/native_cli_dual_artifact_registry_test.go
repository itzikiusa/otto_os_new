package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const registryOldSHA = "9e7ab3892e042a75a7cf21acedb943a69c34bd8eebd1faf314b764fcc68f7019"
const registryNewSHA = "96399ddf8dd9edcfaf2807b901fcda4453059ccc8852546b4e2c49144688a63d"
const registryCompressedDownloadSHA = "7f43a3c4d5f41e42ae6ec275c1531ca44b6018caae15217394fd85181ca1df59"

// Catalog-boundary fixtures only: explicit internal constructor options do NOT
// certify any real transfer direction. Factory admission below requires the coordinator's actual five-gate
// report; it admits only proved CSV/JSON/TLS/readonly, never TSV over TLS.
const registryOldCatalogJSON = `[{"Name":"One","Input":true,"Output":false},{"Name":"ParquetMetadata","Input":true,"Output":false},{"Name":"MySQLDump","Input":true,"Output":false},{"Name":"GeoJSON","Input":true,"Output":true},{"Name":"Hash","Input":false,"Output":true},{"Name":"PNG","Input":false,"Output":true},{"Name":"CapnProto","Input":true,"Output":true},{"Name":"PostgreSQLWire","Input":false,"Output":true},{"Name":"MD","Input":false,"Output":true},{"Name":"Null","Input":false,"Output":true},{"Name":"TSV","Input":true,"Output":true},{"Name":"PrettyCompactMonoBlock","Input":false,"Output":true},{"Name":"JSONEachRowWithProgress","Input":false,"Output":true},{"Name":"JSONCompactStrings","Input":false,"Output":true},{"Name":"JSONStringsEachRowWithProgress","Input":false,"Output":true},{"Name":"Vertical","Input":false,"Output":true},{"Name":"PrettySpaceNoEscapesMonoBlock","Input":false,"Output":true},{"Name":"PrettySpaceNoEscapes","Input":false,"Output":true},{"Name":"Markdown","Input":false,"Output":true},{"Name":"Form","Input":true,"Output":false},{"Name":"ODBCDriver2","Input":false,"Output":true},{"Name":"PrettySpaceMonoBlock","Input":false,"Output":true},{"Name":"PrettyCompactNoEscapesMonoBlock","Input":false,"Output":true},{"Name":"PrettyCompactNoEscapes","Input":false,"Output":true},{"Name":"JSONStringsEachRow","Input":true,"Output":true},{"Name":"PrettyCompact","Input":false,"Output":true},{"Name":"Values","Input":true,"Output":true},{"Name":"PrettyNoEscapesMonoBlock","Input":false,"Output":true},{"Name":"PrettyNoEscapes","Input":false,"Output":true},{"Name":"PrettyMonoBlock","Input":false,"Output":true},{"Name":"AvroConfluent","Input":true,"Output":true},{"Name":"RawBLOB","Input":true,"Output":true},{"Name":"Parquet","Input":true,"Output":true},{"Name":"JSONCompactEachRowWithProgress","Input":false,"Output":true},{"Name":"CustomSeparatedIgnoreSpacesWithNamesAndTypes","Input":true,"Output":false},{"Name":"CustomSeparatedIgnoreSpacesWithNames","Input":true,"Output":false},{"Name":"CustomSeparatedWithNamesAndTypes","Input":true,"Output":true},{"Name":"PrettySpace","Input":false,"Output":true},{"Name":"Arrow","Input":true,"Output":true},{"Name":"JSONAsString","Input":true,"Output":false},{"Name":"CustomSeparatedWithNames","Input":true,"Output":true},{"Name":"CustomSeparated","Input":true,"Output":true},{"Name":"BSONEachRow","Input":true,"Output":true},{"Name":"Template","Input":true,"Output":true},{"Name":"XML","Input":false,"Output":true},{"Name":"ProtobufList","Input":true,"Output":true},{"Name":"ProtobufSingle","Input":true,"Output":true},{"Name":"JSONColumnsWithMetadata","Input":true,"Output":true},{"Name":"TSVRawWithNamesAndTypes","Input":true,"Output":true},{"Name":"Npy","Input":true,"Output":true},{"Name":"TemplateIgnoreSpaces","Input":true,"Output":false},{"Name":"JSONCompactColumns","Input":true,"Output":true},{"Name":"JSONColumns","Input":true,"Output":true},{"Name":"ArrowStream","Input":true,"Output":true},{"Name":"JSONObjectEachRow","Input":true,"Output":true},{"Name":"NDJSON","Input":true,"Output":true},{"Name":"PrettyNDJSON","Input":false,"Output":true},{"Name":"LineAsStringWithNamesAndTypes","Input":false,"Output":true},{"Name":"PrettyJSONLines","Input":false,"Output":true},{"Name":"CSVWithNamesAndTypes","Input":true,"Output":true},{"Name":"ORC","Input":true,"Output":true},{"Name":"Protobuf","Input":true,"Output":true},{"Name":"PrettyJSONEachRow","Input":false,"Output":true},{"Name":"RowBinaryWithNamesAndTypes","Input":true,"Output":true},{"Name":"JSONCompact","Input":true,"Output":true},{"Name":"JSONStrings","Input":false,"Output":true},{"Name":"JSON","Input":true,"Output":true},{"Name":"RawWithNames","Input":true,"Output":true},{"Name":"RowBinaryWithNamesAndTypesAndDefaults","Input":true,"Output":false},{"Name":"MsgPack","Input":true,"Output":true},{"Name":"LineAsStringWithNames","Input":false,"Output":true},{"Name":"JSONCompactStringsEachRowWithProgress","Input":false,"Output":true},{"Name":"LineAsString","Input":true,"Output":true},{"Name":"RowBinaryWithNames","Input":true,"Output":true},{"Name":"RowBinary","Input":true,"Output":true},{"Name":"SQLInsert","Input":false,"Output":true},{"Name":"Native","Input":true,"Output":true},{"Name":"Buffers","Input":true,"Output":true},{"Name":"CustomSeparatedIgnoreSpaces","Input":true,"Output":false},{"Name":"JSONAsObject","Input":true,"Output":false},{"Name":"HiveText","Input":true,"Output":false},{"Name":"RowBinaryWithDefaults","Input":true,"Output":false},{"Name":"JSONCompactStringsEachRowWithNamesAndTypes","Input":true,"Output":true},{"Name":"RawWithNamesAndTypes","Input":true,"Output":true},{"Name":"JSONCompactStringsEachRow","Input":true,"Output":true},{"Name":"TabSeparatedWithNamesAndTypes","Input":true,"Output":true},{"Name":"JSONCompactStringsEachRowWithNames","Input":true,"Output":true},{"Name":"JSONL","Input":true,"Output":true},{"Name":"JSONCompactEachRowWithNamesAndTypes","Input":true,"Output":true},{"Name":"JSONCompactEachRow","Input":true,"Output":true},{"Name":"TSKV","Input":true,"Output":true},{"Name":"Prometheus","Input":false,"Output":true},{"Name":"TSVRaw","Input":true,"Output":true},{"Name":"JSONLines","Input":true,"Output":true},{"Name":"Avro","Input":true,"Output":true},{"Name":"JSONEachRow","Input":true,"Output":true},{"Name":"Pretty","Input":false,"Output":true},{"Name":"TSVRawWithNames","Input":true,"Output":true},{"Name":"TabSeparatedRaw","Input":true,"Output":true},{"Name":"Regexp","Input":true,"Output":false},{"Name":"CSVWithNames","Input":true,"Output":true},{"Name":"Raw","Input":true,"Output":true},{"Name":"MySQLWire","Input":false,"Output":true},{"Name":"TabSeparatedRawWithNamesAndTypes","Input":true,"Output":true},{"Name":"TabSeparatedRawWithNames","Input":true,"Output":true},{"Name":"CSV","Input":true,"Output":true},{"Name":"JSONCompactEachRowWithNames","Input":true,"Output":true},{"Name":"TSVWithNamesAndTypes","Input":true,"Output":true},{"Name":"TabSeparatedWithNames","Input":true,"Output":true},{"Name":"TabSeparated","Input":true,"Output":true},{"Name":"TSVWithNames","Input":true,"Output":true}]`
const registryNewCatalogJSON = `[{"Name":"Arrow","Input":true,"Output":true},{"Name":"ArrowStream","Input":true,"Output":true},{"Name":"Avro","Input":true,"Output":true},{"Name":"AvroConfluent","Input":true,"Output":true},{"Name":"BSONEachRow","Input":true,"Output":true},{"Name":"Buffers","Input":true,"Output":true},{"Name":"CSV","Input":true,"Output":true},{"Name":"CSVWithNames","Input":true,"Output":true},{"Name":"CSVWithNamesAndTypes","Input":true,"Output":true},{"Name":"CapnProto","Input":true,"Output":true},{"Name":"CustomSeparated","Input":true,"Output":true},{"Name":"CustomSeparatedIgnoreSpaces","Input":true,"Output":false},{"Name":"CustomSeparatedIgnoreSpacesWithNames","Input":true,"Output":false},{"Name":"CustomSeparatedIgnoreSpacesWithNamesAndTypes","Input":true,"Output":false},{"Name":"CustomSeparatedWithNames","Input":true,"Output":true},{"Name":"CustomSeparatedWithNamesAndTypes","Input":true,"Output":true},{"Name":"Form","Input":true,"Output":false},{"Name":"Freeform","Input":true,"Output":false},{"Name":"GeoJSON","Input":true,"Output":true},{"Name":"Hash","Input":false,"Output":true},{"Name":"HiveText","Input":true,"Output":true},{"Name":"JSON","Input":true,"Output":true},{"Name":"JSONAsObject","Input":true,"Output":false},{"Name":"JSONAsString","Input":true,"Output":false},{"Name":"JSONColumns","Input":true,"Output":true},{"Name":"JSONColumnsWithMetadata","Input":true,"Output":true},{"Name":"JSONCompact","Input":true,"Output":true},{"Name":"JSONCompactColumns","Input":true,"Output":true},{"Name":"JSONCompactEachRow","Input":true,"Output":true},{"Name":"JSONCompactEachRowWithNames","Input":true,"Output":true},{"Name":"JSONCompactEachRowWithNamesAndTypes","Input":true,"Output":true},{"Name":"JSONCompactEachRowWithProgress","Input":false,"Output":true},{"Name":"JSONCompactStrings","Input":false,"Output":true},{"Name":"JSONCompactStringsEachRow","Input":true,"Output":true},{"Name":"JSONCompactStringsEachRowWithNames","Input":true,"Output":true},{"Name":"JSONCompactStringsEachRowWithNamesAndTypes","Input":true,"Output":true},{"Name":"JSONCompactStringsEachRowWithProgress","Input":false,"Output":true},{"Name":"JSONEachRow","Input":true,"Output":true},{"Name":"JSONEachRowWithProgress","Input":false,"Output":true},{"Name":"JSONL","Input":true,"Output":true},{"Name":"JSONLines","Input":true,"Output":true},{"Name":"JSONObjectEachRow","Input":true,"Output":true},{"Name":"JSONStrings","Input":false,"Output":true},{"Name":"JSONStringsEachRow","Input":true,"Output":true},{"Name":"JSONStringsEachRowWithProgress","Input":false,"Output":true},{"Name":"LineAsString","Input":true,"Output":true},{"Name":"LineAsStringWithNames","Input":false,"Output":true},{"Name":"LineAsStringWithNamesAndTypes","Input":false,"Output":true},{"Name":"MD","Input":false,"Output":true},{"Name":"Markdown","Input":false,"Output":true},{"Name":"MsgPack","Input":true,"Output":true},{"Name":"MySQLDump","Input":true,"Output":false},{"Name":"MySQLWire","Input":false,"Output":true},{"Name":"NDJSON","Input":true,"Output":true},{"Name":"Native","Input":true,"Output":true},{"Name":"Npy","Input":true,"Output":true},{"Name":"Null","Input":false,"Output":true},{"Name":"ODBCDriver2","Input":false,"Output":true},{"Name":"ORC","Input":true,"Output":true},{"Name":"One","Input":true,"Output":false},{"Name":"PNG","Input":false,"Output":true},{"Name":"Parquet","Input":true,"Output":true},{"Name":"ParquetMetadata","Input":true,"Output":false},{"Name":"PostgreSQLWire","Input":false,"Output":true},{"Name":"Pretty","Input":false,"Output":true},{"Name":"PrettyCompact","Input":false,"Output":true},{"Name":"PrettyCompactMonoBlock","Input":false,"Output":true},{"Name":"PrettyCompactNoEscapes","Input":false,"Output":true},{"Name":"PrettyCompactNoEscapesMonoBlock","Input":false,"Output":true},{"Name":"PrettyJSONEachRow","Input":false,"Output":true},{"Name":"PrettyJSONLines","Input":false,"Output":true},{"Name":"PrettyMonoBlock","Input":false,"Output":true},{"Name":"PrettyNDJSON","Input":false,"Output":true},{"Name":"PrettyNoEscapes","Input":false,"Output":true},{"Name":"PrettyNoEscapesMonoBlock","Input":false,"Output":true},{"Name":"PrettySpace","Input":false,"Output":true},{"Name":"PrettySpaceMonoBlock","Input":false,"Output":true},{"Name":"PrettySpaceNoEscapes","Input":false,"Output":true},{"Name":"PrettySpaceNoEscapesMonoBlock","Input":false,"Output":true},{"Name":"Prometheus","Input":false,"Output":true},{"Name":"Protobuf","Input":true,"Output":true},{"Name":"ProtobufList","Input":true,"Output":true},{"Name":"ProtobufSingle","Input":true,"Output":true},{"Name":"Puffin","Input":true,"Output":false},{"Name":"PuffinMetadata","Input":true,"Output":false},{"Name":"Raw","Input":true,"Output":true},{"Name":"RawBLOB","Input":true,"Output":true},{"Name":"RawWithNames","Input":true,"Output":true},{"Name":"RawWithNamesAndTypes","Input":true,"Output":true},{"Name":"Regexp","Input":true,"Output":false},{"Name":"RowBinary","Input":true,"Output":true},{"Name":"RowBinaryWithDefaults","Input":true,"Output":false},{"Name":"RowBinaryWithNames","Input":true,"Output":true},{"Name":"RowBinaryWithNamesAndTypes","Input":true,"Output":true},{"Name":"RowBinaryWithNamesAndTypesAndDefaults","Input":true,"Output":false},{"Name":"SQLInsert","Input":false,"Output":true},{"Name":"SQLite","Input":true,"Output":true},{"Name":"TSKV","Input":true,"Output":true},{"Name":"TSV","Input":true,"Output":true},{"Name":"TSVRaw","Input":true,"Output":true},{"Name":"TSVRawWithNames","Input":true,"Output":true},{"Name":"TSVRawWithNamesAndTypes","Input":true,"Output":true},{"Name":"TSVWithNames","Input":true,"Output":true},{"Name":"TSVWithNamesAndTypes","Input":true,"Output":true},{"Name":"TabSeparated","Input":true,"Output":true},{"Name":"TabSeparatedRaw","Input":true,"Output":true},{"Name":"TabSeparatedRawWithNames","Input":true,"Output":true},{"Name":"TabSeparatedRawWithNamesAndTypes","Input":true,"Output":true},{"Name":"TabSeparatedWithNames","Input":true,"Output":true},{"Name":"TabSeparatedWithNamesAndTypes","Input":true,"Output":true},{"Name":"Template","Input":true,"Output":true},{"Name":"TemplateIgnoreSpaces","Input":true,"Output":false},{"Name":"Values","Input":true,"Output":true},{"Name":"Vertical","Input":false,"Output":true},{"Name":"XML","Input":false,"Output":true}]`

func registryGolden(t *testing.T, newest bool) []FormatInfo {
	t.Helper()
	raw := registryOldCatalogJSON
	if newest {
		raw = registryNewCatalogJSON
	}
	var values []FormatInfo
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		t.Fatal(err)
	}
	return values
}
func registrySorted(values []FormatInfo) []FormatInfo {
	copied := append([]FormatInfo(nil), values...)
	sort.Slice(copied, func(i, j int) bool { return copied[i].Name < copied[j].Name })
	return copied
}
func registryOptions(t *testing.T, sha string, formats []FormatInfo) NativeCLITransferOptions {
	t.Helper()
	opts := nativeCLIUnitOptions(t)
	opts.SHA256 = sha
	opts.QualifiedFormats = append([]FormatInfo(nil), formats...)
	return opts
}
func registryCaps(t *testing.T, sha string, qualified, remote []FormatInfo) []FormatInfo {
	t.Helper()
	adapter, err := newNativeCLITransfers(registryOptions(t, sha, qualified))
	if err != nil {
		t.Fatalf("registered artifact catalog %s unavailable: %v", sha, err)
	}
	caps := (&Driver{nativeCLI: adapter}).nativeCLICapabilities(nativeCLIUnitConfig(), remote)
	values := make([]FormatInfo, 0, len(caps.FileFormats))
	for _, f := range caps.FileFormats {
		values = append(values, FormatInfo{Name: f.Name, Input: f.Input, Output: f.Output})
	}
	return registrySorted(values)
}
func TestDualArtifactRegistryKeepsExactCatalogsPerAdapter(t *testing.T) {
	for _, entry := range []struct {
		name, sha string
		newest    bool
		count     int
	}{{"26.7", registryOldSHA, false, 111}, {"26.10", registryNewSHA, true, 115}} {
		t.Run(entry.name, func(t *testing.T) {
			expected := registryGolden(t, entry.newest)
			if len(expected) != entry.count {
				t.Fatal("fixture catalog length", len(expected))
			}
			got := registryCaps(t, entry.sha, expected, expected)
			if !reflect.DeepEqual(got, registrySorted(expected)) {
				t.Fatalf("per-artifact catalog widened or lost directions: got=%v want=%v", got, expected)
			}
		})
	}
}
func TestDualArtifactRegistryDoesNotUnionNewNamesOrHiveTextDirectionIntoOld(t *testing.T) {
	for _, qualified := range [][]FormatInfo{{{Name: "SQLite", Input: true, Output: true}}, {{Name: "HiveText", Output: true}}} {
		if _, err := newNativeCLITransfers(registryOptions(t, registryOldSHA, qualified)); err == nil {
			t.Fatal("new catalog leaked into old artifact", qualified)
		}
	}
	qualified := []FormatInfo{{Name: "SQLite", Input: true, Output: true}, {Name: "HiveText", Output: true}}
	got := registryCaps(t, registryNewSHA, qualified, qualified)
	if !reflect.DeepEqual(got, registrySorted(qualified)) {
		t.Fatal("new artifact lost its actual directions", got)
	}
	if _, err := newNativeCLITransfers(registryOptions(t, registryNewSHA, []FormatInfo{{Name: "Freeform", Output: true}})); err == nil {
		t.Fatal("input-only26.10 format invented an output direction")
	}
}
func TestDualArtifactRegistryIntersectsRemoteAndQualificationDirections(t *testing.T) {
	qualified := []FormatInfo{{Name: "CSVWithNames", Input: true}, {Name: "JSONEachRow", Output: true}}
	remote := []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}, {Name: "JSONEachRow", Input: true, Output: true}, {Name: "SQLite", Input: true, Output: true}}
	for _, sha := range []string{registryOldSHA, registryNewSHA} {
		got := registryCaps(t, sha, qualified, remote)
		if !reflect.DeepEqual(got, registrySorted(qualified)) {
			t.Fatal("qualification direction/format widened", sha, got)
		}
	}
	if got := registryCaps(t, registryNewSHA, qualified, []FormatInfo{{Name: "CSVWithNames", Output: true}, {Name: "JSONEachRow", Input: true}}); len(got) != 0 {
		t.Fatal("opposite remote directions were unioned", got)
	}
}
func TestDualArtifactRegistryCopiesOptionsAndReturnedCapabilities(t *testing.T) {
	for _, sha := range []string{registryOldSHA, registryNewSHA} {
		opts := registryOptions(t, sha, []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}})
		adapter, err := newNativeCLITransfers(opts)
		if err != nil {
			t.Fatal(err)
		}
		opts.QualifiedFormats[0].Name = "mutated"
		opts.QualifiedFormats[0].Input = false
		driver := &Driver{nativeCLI: adapter}
		remote := []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}}
		first := driver.nativeCLICapabilities(nativeCLIUnitConfig(), remote)
		if len(first.FileFormats) != 1 {
			t.Fatal(first)
		}
		first.FileFormats[0].Name = "mutated"
		first.FileFormats[0].InputEncodings[0] = "mutated"
		second := driver.nativeCLICapabilities(nativeCLIUnitConfig(), remote)
		if len(second.FileFormats) != 1 || second.FileFormats[0].Name != "CSVWithNames" || !second.FileFormats[0].Input || second.FileFormats[0].InputEncodings[0] != "identity" {
			t.Fatal("mutable alias changed later capabilities", second)
		}
	}
	original := NativeCLILocalFormats()
	if !reflect.DeepEqual(registrySorted(original), registrySorted(registryGolden(t, false))) {
		t.Fatal("legacy catalog accessor lost configured artifact semantics")
	}
	original[0].Name = "mutated"
	if !reflect.DeepEqual(registrySorted(NativeCLILocalFormats()), registrySorted(registryGolden(t, false))) {
		t.Fatal("legacy catalog accessor exposes registry storage")
	}
}
func TestDualArtifactRegistryRejectsUnknownDigest(t *testing.T) {
	for _, sha := range []string{strings.Repeat("f", 64), registryCompressedDownloadSHA} {
		if _, err := newNativeCLITransfers(registryOptions(t, sha, []FormatInfo{{Name: "CSVWithNames", Input: true}})); err == nil {
			t.Fatal("unknown or compressed nonruntime artifact accepted", sha)
		}
	}
}
func registrySymlink(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "synthetic-never-executed")
	if err := os.WriteFile(target, []byte("synthetic factory policy fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "configured-client")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return dir, target, link
}
func TestDualArtifactRegistryRetainsConfiguredOldSymlinkFactory(t *testing.T) {
	dir, target, link := registrySymlink(t)
	opts, err := nativeCLIOptionsForSelection(context.Background(), link, dir, 4096, func(ctx context.Context, path, sha string) error {
		if path != target {
			t.Fatal("configured symlink target changed", path)
		}
		if sha != registryOldSHA {
			return errors.New("not the selected old artifact")
		}
		return nil
	})
	if err != nil || opts.SHA256 != registryOldSHA || opts.Binary != target || !opts.TLSQualified || !opts.ManagedReadonlyQualified || len(opts.QualifiedFormats) != 2 {
		t.Fatal("old configured connection lost qualification", opts, err)
	}
}
func TestDualArtifactRegistryActuallyQualifiedNewArtifactPreservesConfiguredSymlinkFactory(t *testing.T) {
	dir, target, link := registrySymlink(t)
	opts, err := nativeCLIOptionsForSelection(context.Background(), link, dir, 4096, func(ctx context.Context, path, sha string) error {
		if path != target {
			t.Fatal("selected new target changed", path)
		}
		if sha != registryNewSHA {
			return errors.New("not the selected new artifact")
		}
		return nil
	})
	if err != nil || opts.Binary != target || opts.SHA256 != registryNewSHA || !opts.TLSQualified || !opts.ManagedReadonlyQualified {
		t.Fatal("actually qualified new artifact unavailable", opts, err)
	}
	expected := []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}, {Name: "JSONEachRow", Input: true, Output: true}}
	if !reflect.DeepEqual(registrySorted(opts.QualifiedFormats), registrySorted(expected)) {
		t.Fatal("factory advertised directions outside actual TLS qualification", opts.QualifiedFormats)
	}
}
