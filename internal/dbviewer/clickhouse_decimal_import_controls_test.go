package dbviewer

import (
	"context"
	"os"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbdrivers/model"
	"path/filepath"
	"reflect"
	"testing"
)

func TestClickHousePrecisionOptInDoesNotChangeOtherEngineImports(t *testing.T) {
	const input = `[{"amount":999999999999.999999}]`
	legacy, err := importer.ParseRows(importer.JSON, []byte(input))
	mustOK(t, err)
	for _, engine := range []model.Engine{model.Mysql, model.Postgres, model.Mongodb} {
		t.Run(string(engine), func(t *testing.T) {
			s, _, connection, base := resolutionFixture(t)
			base.engine = engine
			sqlDriver := &importSQLBoundary{resolutionDriver: base}
			mongoDriver := &mongoImportBoundary{resolutionDriver: base}
			if engine == model.Mongodb {
				s.registry.drivers[engine] = mongoDriver
			} else {
				s.registry.drivers[engine] = sqlDriver
			}
			_, err := s.pool.Writer.Exec(`UPDATE connections SET kind=? WHERE id=?`, string(engine), connection.ID)
			mustOK(t, err)
			path := filepath.Join(t.TempDir(), "legacy.json")
			mustOK(t, os.WriteFile(path, []byte(input), 0600))
			_, err = s.ImportFromPath(context.Background(), connection.ID, "root", path, importer.JSON, "legacy_target", 100, false)
			mustOK(t, err)
			if engine == model.Mongodb {
				if !reflect.DeepEqual(mongoDriver.rows, legacy.Rows) {
					t.Fatal("Mongo source numeric policy changed", mongoDriver.rows, legacy.Rows)
				}
				return
			}
			flavor := importer.Mysql
			if engine == model.Postgres {
				flavor = importer.Postgres
			}
			want, err := importer.BuildInsertBatch("legacy_target", legacy.Columns, legacy.Rows, flavor)
			mustOK(t, err)
			if !reflect.DeepEqual(sqlDriver.statements, []string{want}) {
				t.Fatal("non-ClickHouse source SQL changed", sqlDriver.statements, want)
			}
		})
	}
}
