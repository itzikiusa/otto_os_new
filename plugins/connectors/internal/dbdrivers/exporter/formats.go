package exporter

import "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"

func Extension(format model.ExportFormat) string {
	switch format {
	case model.CSV, model.CSVWithNames:
		return "csv"
	case model.TSV, model.TSVWithNames:
		return "tsv"
	case model.JSON:
		return "json"
	case model.NDJSON:
		return "ndjson"
	}
	return ""
}
func ClickHouseFormat(format model.ExportFormat) (string, bool) {
	switch format {
	case model.CSV:
		return "CSV", true
	case model.CSVWithNames:
		return "CSVWithNames", true
	case model.TSV:
		return "TabSeparated", true
	case model.TSVWithNames:
		return "TabSeparatedWithNames", true
	case model.NDJSON:
		return "JSONEachRow", true
	}
	return "", false
}
