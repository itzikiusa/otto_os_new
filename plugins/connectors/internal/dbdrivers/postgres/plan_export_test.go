package postgres

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestQueryPlanWrapsWithoutAnalyzeInsideReadOnlyTransaction(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "EXPLAIN (FORMAT JSON) SELECT * FROM orders" {
			if !req.ReadOnly {
				t.Error("plan executed outside native read-only transaction")
			}
			return fixtureRows([]string{"QUERY PLAN"}, []uint32{pgtype.JSONOID}, []any{[]any{map[string]any{"Plan": map[string]any{"Node Type": "Seq Scan", "Relation Name": "orders", "Plan Rows": 3, "Total Cost": 10}}}})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	plan, err := driver.QueryPlan(ctx, cfg, " SELECT * FROM orders; ", ptr("shop"))
	if err != nil || plan.Engine != "postgres" || plan.Root.Op != "Seq Scan" || plan.Root.Object == nil || *plan.Root.Object != "orders" || plan.Root.EstRows == nil || *plan.Root.EstRows != 3 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	var planCommands []wireRequest
	for _, req := range f.seen() {
		if req.SQL == "SELECT * FROM orders" || strings.Contains(req.SQL, "ANALYZE") {
			t.Fatalf("raw/analyzed statement executed: %s", req.SQL)
		}
		switch req.SQL {
		case "BEGIN READ ONLY", `SET search_path TO "shop"`, "EXPLAIN (FORMAT JSON) SELECT * FROM orders", "ROLLBACK":
			planCommands = append(planCommands, req)
		}
	}
	if len(planCommands) != 4 || planCommands[0].exchange != planCommands[1].exchange ||
		planCommands[1].exchange != planCommands[2].exchange || planCommands[3].exchange != planCommands[2].exchange+1 {
		t.Fatalf("expected one exchange for plan setup and execution, followed by rollback: %+v", planCommands)
	}
}

func TestQueryPlanDoesNotExecuteAfterSetupError(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		t.Errorf("planner executed after setup failed: %s", req.SQL)
		return unsupportedFixture(req)
	})
	f.mu.Lock()
	f.failSetupSQL = `SET search_path TO "fixture_denied"`
	f.mu.Unlock()
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	_, err := driver.QueryPlan(ctx, cfg, "SELECT * FROM orders", ptr("fixture_denied"))
	if err == nil || !strings.Contains(err.Error(), "private fixture setup denied\nSQLSTATE: 42501") {
		t.Fatalf("unexpected setup error: %v", err)
	}
	seen := f.seen()
	if len(seen) == 0 || seen[len(seen)-1].SQL != "ROLLBACK" {
		t.Fatalf("failed setup transaction was not rolled back: %+v", seen)
	}
}

func TestNativeExportStreamsBeyondInteractiveDefaultAcrossSixFormats(t *testing.T) {
	for _, format := range []model.ExportFormat{model.CSV, model.CSVWithNames, model.TSV, model.TSVWithNames, model.JSON, model.NDJSON} {
		t.Run(string(format), func(t *testing.T) {
			f := newWireFixture(t, func(req wireRequest) wireResult {
				if req.SQL == "SELECT id FROM export_rows" {
					if !req.ReadOnly {
						t.Error("export escaped native readonly barrier")
					}
					rows := make([][]any, 1100)
					for i := range rows {
						rows[i] = []any{int32(i)}
					}
					return fixtureRows([]string{"id"}, []uint32{pgtype.Int4OID}, rows...)
				}
				return unsupportedFixture(req)
			})
			driver := newFixtureDriver(t)
			ctx := fixtureContext(t)
			cfg := f.config()
			defer driver.Close(ctx, cfg.CacheKey())
			var out bytes.Buffer
			counts, err := driver.ExportToWriter(ctx, cfg, "SELECT id FROM export_rows", ptr("shop"), format, nil, exporter.NewDirectWriter(&out))
			if err != nil || counts.Rows != 1100 || counts.Bytes != uint64(out.Len()) || !strings.Contains(out.String(), "1099") {
				t.Fatalf("full export counts %+v bytes%d err%v", counts, out.Len(), err)
			}
			out.Reset()
			counts, err = driver.ExportToWriter(ctx, cfg, "SELECT id FROM export_rows", nil, format, ptr(uint64(2)), exporter.NewDirectWriter(&out))
			if err != nil || counts.Rows != 2 || counts.Bytes != uint64(out.Len()) {
				t.Fatalf("explicit export cap %+v %v", counts, err)
			}
		})
	}
}

func TestLateNativeExportErrorCannotBecomePartialSuccess(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT id FROM late_error" {
			result := fixtureRows([]string{"id"}, []uint32{pgtype.Int4OID}, []any{int32(1)})
			result.lateFailure = &pgproto3.ErrorResponse{Severity: "ERROR", Code: "XX001", Message: "private fixture late failure"}
			return result
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	var out bytes.Buffer
	counts, err := driver.ExportToWriter(ctx, cfg, "SELECT id FROM late_error", nil, model.CSV, nil, exporter.NewDirectWriter(&out))
	if err == nil || !strings.Contains(err.Error(), "private fixture late failure") || counts.Rows != 0 || out.Len() == 0 {
		t.Fatalf("late failure hidden: counts%+v bytes%d error%v", counts, out.Len(), err)
	}
}

type failingPacedWriter struct {
	bytes.Buffer
	rows     int
	sentinel error
}

func (w *failingPacedWriter) Pace(context.Context) error {
	w.rows++
	if w.rows >= 2 {
		return w.sentinel
	}
	return nil
}
func (w *failingPacedWriter) Close() error { return nil }

func TestExportPropagatesBackpressureFailureAndRejectsNonRowCommands(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT id FROM paced" {
			return fixtureRows([]string{"id"}, []uint32{pgtype.Int4OID}, []any{int32(1)}, []any{int32(2)}, []any{int32(3)})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	writer := &failingPacedWriter{sentinel: errors.New("private fixture sink stopped")}
	_, err := driver.ExportToWriter(ctx, cfg, "SELECT id FROM paced", nil, model.NDJSON, nil, writer)
	if err == nil || !strings.Contains(err.Error(), "private fixture sink stopped") || writer.rows != 2 {
		t.Fatalf("paced export %v rows%d", err, writer.rows)
	}
	before := len(f.seen())
	_, err = driver.ExportToWriter(ctx, cfg, "UPDATE t SET a=1", nil, model.CSV, nil, exporter.NewDirectWriter(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "row-returning statements only") || len(f.seen()) != before {
		t.Fatalf("write export reached server: %v", err)
	}
}

func TestInheritedFileExportAndUnsupportedImportDefaults(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT id FROM file_rows" {
			return fixtureRows([]string{"id"}, []uint32{pgtype.Int4OID}, []any{int32(7)})
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer d.Close(ctx, cfg.CacheKey())
	dest := filepath.Join(t.TempDir(), "private-fixture.csv")
	counts, e := d.ExportToPath(ctx, cfg, "SELECT id FROM file_rows", nil, model.CSVWithNames, nil, dest)
	data, readErr := os.ReadFile(dest)
	if e != nil || readErr != nil || string(data) != "id\n7\n" || counts.Rows != 1 || counts.Bytes != uint64(len(data)) {
		t.Fatalf("file export %+v %q %v %v", counts, data, e, readErr)
	}
	before := len(f.seen())
	inserted, batches, e := d.ImportRows(ctx, cfg, "file_rows", []string{"id"}, [][]any{{1}}, 10, nil)
	if e == nil || !strings.Contains(e.Error(), "file import is not supported for this engine") || inserted != 0 || batches != 0 || len(f.seen()) != before {
		t.Fatalf("unsupported source import %d %d %v", inserted, batches, e)
	}
}
