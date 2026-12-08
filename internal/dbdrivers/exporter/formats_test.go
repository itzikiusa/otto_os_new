package exporter

import (
	"otto/internal/dbdrivers/model"
	"testing"
)

func TestExportFormatExtensionAndCHNativeFormat(t *testing.T) {
	for _, c := range []struct {
		f       model.ExportFormat
		ext, ch string
	}{{model.CSV, "csv", "CSV"}, {model.CSVWithNames, "csv", "CSVWithNames"}, {model.TSV, "tsv", "TabSeparated"}, {model.TSVWithNames, "tsv", "TabSeparatedWithNames"}, {model.JSON, "json", ""}, {model.NDJSON, "ndjson", "JSONEachRow"}} {
		if Extension(c.f) != c.ext {
			t.Fatal(c)
		}
		native, ok := ClickHouseFormat(c.f)
		if native != c.ch || ok != (c.ch != "") {
			t.Fatal(c, native, ok)
		}
	}
}
