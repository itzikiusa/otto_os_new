package dbviewer

import (
	"context"
	"os"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbdrivers/model"
	"path/filepath"
	"testing"
)

// Exercise the real Import dialog service boundary, including source parser,
// authorization, batch generation and guarded RunTracked. The existing test
// driver records the actual SQL; this does not claim a ClickHouse server run.
func TestClickHouseGenericImportPreservesDecimal186Coefficient(t *testing.T) {
	for _, tc := range []struct {
		name string
		format importer.Format
		input string
		values string
	}{
		{"csv-string-control", importer.CSV, "amount\n999999999999.999999\n-999999999999.999999\n", "('999999999999.999999'), ('-999999999999.999999')"},
		{"json-quoted-string-control", importer.JSON, `[{"amount":"999999999999.999999"},{"amount":"-999999999999.999999"}]`, "('999999999999.999999'), ('-999999999999.999999')"},
		{"json-null-control", importer.JSON, `[{"amount":null}]`, "(NULL)"},
		{"json-unquoted-max-adjacent-negative", importer.JSON, `[{"amount":999999999999.999999},{"amount":999999999999.999998},{"amount":-999999999999.999999}]`, "(999999999999.999999), (999999999999.999998), (-999999999999.999999)"},
		{"ndjson-unquoted-max-adjacent-negative", importer.NDJSON, "{\"amount\":999999999999.999999}\n{\"amount\":999999999999.999998}\n{\"amount\":-999999999999.999999}\n", "(999999999999.999999), (999999999999.999998), (-999999999999.999999)"},
		{"json-nested-array-null-decimals", importer.JSON, `[{"amount":[999999999999.999999,null,-999999999999.999999]}]`, "('[999999999999.999999,null,-999999999999.999999]')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, connection, base := resolutionFixture(t)
			base.engine = model.Clickhouse
			driver := &importSQLBoundary{resolutionDriver: base}
			s.registry.drivers[model.Clickhouse] = driver
			_, err := s.pool.Writer.Exec(`UPDATE connections SET kind='clickhouse' WHERE id=?`, connection.ID)
			mustOK(t, err)
			path := filepath.Join(t.TempDir(), "decimal-input")
			mustOK(t, os.WriteFile(path, []byte(tc.input), 0600))
			_, err = s.ImportFromPath(context.Background(), connection.ID, "root", path, tc.format, "decimal_target", 100, false)
			mustOK(t, err)
			want := "INSERT INTO `decimal_target` (`amount`) VALUES " + tc.values
			if len(driver.statements) != 1 || driver.statements[0] != want {
				t.Fatalf("Decimal(18,6) coefficient changed before the actual driver boundary: got %q; want %q", driver.statements, want)
			}
		})
	}
}
