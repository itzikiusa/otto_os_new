package dbviewer

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
)

func TestImportHostGateUnsupportedAndCapBeforeRead(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	_, e := s.ImportFromPath(ctx, c.ID, "alice", "missing", importer.CSV, "table", 500, false)
	assertErrorKind(t, e, core.Forbidden, "root")
	_, e = s.ImportFromPath(ctx, c.ID, "root", "missing", importer.CSV, "table", 500, false)
	assertErrorKind(t, e, core.Invalid, "not supported for redis")
	_, e = s.pool.Writer.Exec(`UPDATE connections SET kind='postgres' WHERE id=?`, c.ID)
	mustOK(t, e)
	file := mustValue(os.CreateTemp(t.TempDir(), "oversized"))
	mustOK(t, file.Truncate(100*1024*1024+1))
	mustOK(t, file.Close())
	_, e = s.ImportFromPath(ctx, c.ID, "root", file.Name(), importer.CSV, "table", 500, false)
	assertErrorKind(t, e, core.Invalid, "larger than the 100 MiB import cap")
}

type importSQLBoundary struct {
	*resolutionDriver
	statements []string
	failAt     int
}

func (d *importSQLBoundary) RunTracked(_ context.Context, _ model.Config, req model.QueryRequest, _ *model.CancelToken) (model.QueryResult, error) {
	d.statements = append(d.statements, req.Statement)
	if d.failAt == len(d.statements) {
		return model.QueryResult{}, core.Error{Kind: core.Upstream, Detail: "fixture batch failed"}
	}
	count := uint64(1)
	return model.QueryResult{RowsAffected: &count}, nil
}
func TestSQLImportBatchesUseGuardedRunAndOnePartialSummary(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	ctx := context.Background()
	base.engine = model.Postgres
	driver := &importSQLBoundary{resolutionDriver: base}
	s.registry.drivers[model.Postgres] = driver
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='postgres' WHERE id=?`, c.ID)
	mustOK(t, e)
	path := t.TempDir() + "/input.csv"
	mustOK(t, os.WriteFile(path, []byte("name,score\nAlice,1\nBob,2\nCarol,3\n"), 0600))
	counts := mustValue(s.ImportFromPath(ctx, c.ID, "root", path, importer.CSV, "people", 2, false))
	if counts.Rows != 2 || counts.Batches != 2 || len(driver.statements) != 2 || !strings.Contains(driver.statements[0], `INSERT INTO "people" ("name", "score") VALUES`) {
		t.Fatal(counts, driver.statements)
	}
	history := mustValue(s.repository.ListHistory(ctx, c.ID, 10))
	if len(history) != 1 || history[0].Statement != "import 2 row(s) in 2 batch(es) → people" || !history[0].OK {
		t.Fatal(history)
	}
	driver.failAt = 4
	_, e = s.ImportFromPath(ctx, c.ID, "root", path, importer.CSV, "people", 1, false)
	assertErrorKind(t, e, core.Upstream, "fixture batch failed")
	history = mustValue(s.repository.ListHistory(ctx, c.ID, 10))
	if len(history) != 2 || history[0].Statement != "import 1 row(s) in 1 batch(es) → people" || history[0].OK {
		t.Fatal(history)
	}
}

type mongoImportBoundary struct {
	*resolutionDriver
	rows    [][]any
	columns []string
	batch   int
	calls   int
}

func (d *mongoImportBoundary) ImportRows(_ context.Context, _ model.Config, _ string, columns []string, rows [][]any, batch int, _ *string) (uint64, uint64, error) {
	d.calls++
	d.rows = rows
	d.columns = columns
	d.batch = batch
	return uint64(len(rows)), 1, nil
}
func TestMongoImportCoercesDelimitedTypesAndRecordsDocumentSummary(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	ctx := context.Background()
	base.engine = model.Mongodb
	driver := &mongoImportBoundary{resolutionDriver: base}
	s.registry.drivers[model.Mongodb] = driver
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='mongodb' WHERE id=?`, c.ID)
	mustOK(t, e)
	path := t.TempDir() + "/input.csv"
	mustOK(t, os.WriteFile(path, []byte("name,enabled,score,literal,empty\nAlice,true,42,null,\n"), 0600))
	counts := mustValue(s.ImportFromPath(ctx, c.ID, "root", path, importer.CSV, "people", 200, false))
	if counts.Rows != 1 || counts.Batches != 1 || driver.calls != 1 || driver.batch != 200 || driver.rows[0][0] != "Alice" || driver.rows[0][1] != true || driver.rows[0][2] != json.Number("42") || driver.rows[0][3] != "null" || driver.rows[0][4] != nil {
		t.Fatal(counts, driver.rows)
	}
	if len(mustValue(s.repository.ListHistory(ctx, c.ID, 10))) != 1 {
		t.Fatal("missing Mongo summary")
	}
	// Explicit JSON strings retain their types; only CSV/TSV are coerced.
	mustOK(t, os.WriteFile(path, []byte(`[{"enabled":"true","score":"42"}]`), 0600))
	_ = mustValue(s.ImportFromPath(ctx, c.ID, "root", path, importer.JSON, "people", 200, false))
	if driver.rows[0][0] != "true" || driver.rows[0][1] != "42" {
		t.Fatal("JSON string coerced", driver.rows)
	}
}
