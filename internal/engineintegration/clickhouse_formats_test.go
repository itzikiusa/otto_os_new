//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"otto/internal/dbdrivers/clickhouse"
)

// These are format-compatible fixtures, not a claim that every ClickHouse
// type has an equivalent in every file format. Official format contracts:
// https://clickhouse.com/docs/reference/formats/Avro/Avro
// https://clickhouse.com/docs/reference/formats/Arrow/ArrowStream
// https://clickhouse.com/docs/reference/formats/Parquet/Parquet
// Avro uses bytes for String by default. Arrow/Parquet explicitly use Binary
// rather than asserting that arbitrary String bytes are valid UTF8. JSON gets
// its own valid-UTF8 payload while retaining NUL/control/Unicode coverage.
func TestClickHouseGenericRawFormatRoundTrips(t *testing.T) {
	f := newInterop(t)
	version := strings.TrimSpace(string(f.post(t, "SELECT version() FORMAT TabSeparated", nil)))
	catalog, err := f.driver.DiscoverFormats(context.Background(), f.config("http"))
	if err != nil {
		t.Fatalf("actual system.formats discovery failed: %v", err)
	}
	type capability struct {
		Name   string `json:"name"`
		Input  bool   `json:"input"`
		Output bool   `json:"output"`
	}
	report := struct {
		ServerVersion string       `json:"server_version"`
		Formats       []capability `json:"formats"`
	}{ServerVersion: version, Formats: make([]capability, 0, len(catalog))}
	known := make(map[string]clickhouse.FormatInfo, len(catalog))
	for _, entry := range catalog {
		known[entry.Name] = entry
		report.Formats = append(report.Formats, capability{entry.Name, entry.Input, entry.Output})
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("actual_system_formats=%s", raw)
	if version == "" || len(catalog) == 0 {
		t.Fatal("actual server version/catalog was empty")
	}
	formats := []struct {
		name     string
		settings map[string]string
		jsonText bool
	}{
		{"TSVWithNamesAndTypes", nil, false},
		{"JSONCompactEachRowWithNamesAndTypes", map[string]string{
			"output_format_json_quote_decimals": "1", "output_format_json_quote_64bit_integers": "1",
			"output_format_json_named_tuples_as_objects": "0", "input_format_json_named_tuples_as_objects": "0",
		}, true},
		{"Native", nil, false},
		{"Parquet", map[string]string{"output_format_parquet_string_as_string": "0"}, false},
		{"ArrowStream", map[string]string{"output_format_arrow_string_as_string": "0"}, false},
		{"Avro", nil, false},
	}
	for _, format := range formats {
		t.Run(format.name, func(t *testing.T) {
			capability, ok := known[format.name]
			if !ok {
				t.Fatalf("coverage failure: requested format %s absent from actual server %s system.formats; no substitute/skip", format.name, version)
			}
			if !capability.Input || !capability.Output {
				t.Fatalf("coverage failure: %s actual input=%t output=%t; bidirectional support required", format.name, capability.Input, capability.Output)
			}
			slug := strings.ToLower(format.name)
			source, copy := "formats_"+slug+"_source", "formats_"+slug+"_copy"
			columns := []string{"n", "amount", "nullable", "raw", "nested", "pair"}
			schema := " (n UInt32,amount Decimal(18,6),nullable Nullable(Decimal(18,6)),raw String,nested Array(Nullable(Decimal(18,6))),pair Tuple(amount Decimal(18,6),note Nullable(String))) ENGINE=Memory"
			for _, table := range []string{source, copy} {
				f.post(t, "CREATE TABLE "+tableName(f.owner.Database, table)+schema, nil)
			}
			rows := genericFormatRows(format.jsonText)
			for i, row := range rows {
				nullable := "CAST('" + row.amount + "' AS Nullable(Decimal(18,6)))"
				note := "CAST(unhex('CEB2') AS Nullable(String))"
				if row.isNull {
					nullable = "CAST(NULL AS Nullable(Decimal(18,6)))"
					note = "CAST(NULL AS Nullable(String))"
				}
				sql := fmt.Sprintf("INSERT INTO %s SELECT toUInt32(%d),CAST('%s' AS Decimal(18,6)),%s,unhex('%s'),CAST([NULL,CAST('-0.000001' AS Decimal(18,6)),CAST('0.000001' AS Decimal(18,6))] AS Array(Nullable(Decimal(18,6)))),CAST(tuple(CAST('%s' AS Decimal(18,6)),%s) AS Tuple(amount Decimal(18,6),note Nullable(String)))", tableName(f.owner.Database, source), i+1, row.amount, nullable, row.hex, row.amount, note)
				f.post(t, sql, nil)
			}
			assertGenericFormatValues(t, f, source, rows)
			selectSQL := "SELECT n,amount,nullable,raw,nested,pair FROM " + tableName(f.owner.Database, source) + " ORDER BY n"
			var artifact bytes.Buffer
			exported, err := f.driver.RawExport(context.Background(), f.config("http"), clickhouse.RawExportRequest{
				Database: f.owner.Database, Statement: selectSQL, Options: clickhouse.RawOptions{Format: format.name, Settings: format.settings, QueryID: "formats-export-" + slug},
			}, &artifact)
			if err != nil || (exported.Completion != "framed-final-progress" && exported.Completion != "tagged-http-eof") || exported.Bytes == nil || *exported.Bytes != uint64(artifact.Len()) || artifact.Len() == 0 {
				t.Fatalf("actual %s export: %+v error=%v artifact_bytes=%d", format.name, exported, err, artifact.Len())
			}
			t.Logf("format=%s actual_artifact_bytes=%d sha256=%x completion=%s", format.name, artifact.Len(), sha256.Sum256(artifact.Bytes()), exported.Completion)
			imported, err := f.driver.RawImport(context.Background(), f.config("http"), clickhouse.RawImportRequest{
				Database: f.owner.Database, Table: copy, Columns: columns, Options: clickhouse.RawOptions{Format: format.name, Settings: format.settings, QueryID: "formats-import-" + slug},
			}, io.NopCloser(bytes.NewReader(artifact.Bytes())))
			if err != nil || (imported.Completion != "framed-final-progress" && imported.Completion != "tagged-http-eof") || imported.Bytes == nil || *imported.Bytes != uint64(artifact.Len()) {
				t.Fatalf("actual %s reimport: %+v error=%v artifact_bytes=%d", format.name, imported, err, artifact.Len())
			}
			// Expected rows were constructed independently before export. Comparing
			// source/copy alone could allow a symmetric type conversion bug to pass.
			assertGenericFormatValues(t, f, copy, rows)
			sourceSchema := f.post(t, "SELECT name,type FROM system.columns WHERE database='"+f.owner.Database+"' AND table='"+source+"' ORDER BY position FORMAT TabSeparatedRaw", nil)
			copySchema := f.post(t, "SELECT name,type FROM system.columns WHERE database='"+f.owner.Database+"' AND table='"+copy+"' ORDER BY position FORMAT TabSeparatedRaw", nil)
			if !bytes.Equal(sourceSchema, copySchema) {
				t.Fatalf("format %s target schema changed: source=%q target=%q", format.name, sourceSchema, copySchema)
			}
		})
	}
}

type genericFormatRow struct {
	amount, hex string
	isNull      bool
}

func genericFormatRows(jsonText bool) []genericFormatRow {
	binary := "FF0001"
	if jsonText {
		binary = "00CEB201"
	}
	return []genericFormatRow{
		{"0.000001", binary, false},
		{"-0.000001", "", true},
		{"0.000000", "000A095C22", false},
		{"123456789012.123456", "CEB2", false},
		{"1.230000", "F09F9880", false},
	}
}
func assertGenericFormatValues(t *testing.T, f *interopFixture, table string, rows []genericFormatRow) {
	t.Helper()
	// Decimal toString is checked as exact canonical text; no float conversion.
	// Binary hex, null flags and individual nested values make string/default/
	// JSON/grid coercions observable even when the aggregate sum is unchanged.
	sql := "SELECT n,toString(amount),isNull(nullable),ifNull(toString(nullable),'NULL'),hex(raw),length(nested),isNull(nested[1]),ifNull(toString(nested[2]),'NULL'),ifNull(toString(nested[3]),'NULL'),toString(tupleElement(pair,1)),isNull(tupleElement(pair,2)),hex(ifNull(tupleElement(pair,2),'')) FROM " + tableName(f.owner.Database, table) + " ORDER BY n FORMAT TabSeparatedRaw"
	var want strings.Builder
	for i, row := range rows {
		amount := serverDecimalValue(row.amount).(string)
		nullFlag, nullable, noteHex := "0", amount, "CEB2"
		if row.isNull {
			nullFlag, nullable, noteHex = "1", "NULL", ""
		}
		fmt.Fprintf(&want, "%d\t%s\t%s\t%s\t%s\t3\t1\t-0.000001\t0.000001\t%s\t%s\t%s\n", i+1, amount, nullFlag, nullable, row.hex, amount, nullFlag, noteHex)
	}
	actual := f.post(t, sql, nil)
	if string(actual) != want.String() {
		t.Fatalf("independent exact server oracle %s:\ngot %q\nwant %q", table, actual, want.String())
	}
}
