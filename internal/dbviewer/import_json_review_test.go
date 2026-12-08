package dbviewer

import (
	"context"
	"os"
	"otto/internal/core"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestImportEntireJSONRejectedBeforeAnySQLOrDocumentWrite(t *testing.T) {
	for _, engine := range []model.Engine{model.Clickhouse, model.Mongodb} {
		t.Run(string(engine), func(t *testing.T) {
			s, _, c, base := resolutionFixture(t)
			base.engine = engine
			sqlDriver := &importSQLBoundary{resolutionDriver: base}
			mongoDriver := &mongoImportBoundary{resolutionDriver: base}
			if engine == model.Clickhouse {
				s.registry.drivers[engine] = sqlDriver
			} else {
				s.registry.drivers[engine] = mongoDriver
			}
			_, e := s.pool.Writer.Exec(`UPDATE connections SET kind=? WHERE id=?`, string(engine), c.ID)
			mustOK(t, e)
			for _, f := range []importer.Format{importer.JSON, importer.NDJSON} {
				for _, bad := range []string{`{"n":1e400}`, `{"n":"\ud800"}`, `{"n":` + strings.Repeat("[", 129) + "0" + strings.Repeat("]", 129) + `}`} {
					// Valid first row + invalid later row + batch-size1 must not partially insert.
					input := `{"n":1}` + "\n" + bad
					if f == importer.JSON {
						input = `[{"n":1},` + bad + "]"
					}
					path := t.TempDir() + "/import.json"
					mustOK(t, os.WriteFile(path, []byte(input), 0600))
					_, e = s.ImportFromPath(context.Background(), c.ID, "root", path, f, "private_target", 1, false)
					assertErrorKind(t, e, core.Invalid, "invalid ")
					if len(sqlDriver.statements) != 0 || mongoDriver.calls != 0 {
						t.Fatal("invalid fullfile reached write boundary", sqlDriver.statements, mongoDriver.calls)
					}
				}
			}
			if len(mustValue(s.repository.ListHistory(context.Background(), c.ID, 10))) != 0 {
				t.Fatal("parse refusal recorded write history")
			}
		})
	}
}
