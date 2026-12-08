package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/plan"
	"github.com/jackc/pgx/v5/pgconn"
)

var _ model.Driver = (*Driver)(nil)

func (d *Driver) QueryPlan(ctx context.Context, cfg model.Config, statement string, node *string) (model.DBQueryPlan, error) {
	stmt := strings.TrimRight(strings.TrimSpace(statement), ";")
	if stmt == "" {
		return model.DBQueryPlan{}, invalid("empty statement")
	}
	if e := cfg.Check(); e != nil {
		return model.DBQueryPlan{}, e
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	l, e := d.lease(ctx, cfg)
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	defer l.release()
	conn := l.conn.PgConn()
	defer func() {
		if conn.TxStatus() != 'I' {
			l.rollback()
		}
	}()
	// PostgreSQL skips the rest of the extended batch after an error until
	// Sync. EXPLAIN stays in the read-only transaction with the scoped search path.
	var batch pgconn.Batch
	batch.ExecParams("BEGIN READ ONLY", nil, nil, nil, nil)
	batch.ExecParams(searchPathSQL(trimNode(node)), nil, nil, nil, nil)
	batch.ExecParams("EXPLAIN (FORMAT JSON) "+stmt, nil, nil, nil, []int16{1})
	results, e := conn.ExecBatch(ctx, &batch).ReadAll()
	if e != nil {
		return model.DBQueryPlan{}, upstream(e)
	}
	if len(results) != 3 || len(results[2].Rows) == 0 || len(results[2].Rows[0]) == 0 {
		return model.DBQueryPlan{}, upstream(fmt.Errorf("no rows returned by a query that expected to return at least one row"))
	}
	result := results[2]
	field := result.FieldDescriptions[0]
	raw, e := decodeCell(l.conn.TypeMap(), field.DataTypeOID, field.Format, result.Rows[0][0])
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	if e := cfg.Check(); e != nil {
		return model.DBQueryPlan{}, e
	}
	return model.DBQueryPlan{Engine: "postgres", Root: plan.FromPGJSON(raw), Raw: raw}, nil
}
func trimNode(node *string) *string {
	if node == nil {
		return nil
	}
	s := strings.TrimSpace(*node)
	if s == "" {
		return nil
	}
	return &s
}
func internalExport(stage string, e error) error {
	return core.Error{Kind: core.Internal, Detail: stage + ": " + e.Error()}
}

func (d *Driver) ExportToWriter(ctx context.Context, cfg model.Config, statement string, node *string, format model.ExportFormat, maxRows *uint64, writer model.ExportWriter) (model.ExportCounts, error) {
	stmt := strings.TrimSpace(statement)
	if stmt == "" {
		return model.ExportCounts{}, invalid("empty statement")
	}
	if !returnsRows(stmt) {
		return model.ExportCounts{}, invalid("export supports row-returning statements only")
	}
	if e := cfg.Check(); e != nil {
		return model.ExportCounts{}, e
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	l, e := d.lease(ctx, cfg)
	if e != nil {
		return model.ExportCounts{}, e
	}
	defer l.release()
	if _, e = l.simple(ctx, "BEGIN READ ONLY"); e != nil {
		return model.ExportCounts{}, e
	}
	defer l.rollback()
	if _, e = l.simple(ctx, searchPathSQL(trimNode(node))); e != nil {
		return model.ExportCounts{}, e
	}
	r := l.conn.PgConn().ExecParams(ctx, stmt, nil, nil, nil, []int16{1})
	sink := exporter.NewSink(writer, format)
	header := false
	n := uint64(0)
	unread := false
	for r.NextRow() {
		if maxRows != nil && n >= *maxRows {
			unread = true
			break
		}
		fields := r.FieldDescriptions()
		if !header {
			columns, e := l.columns(ctx, fields)
			if e != nil {
				l.retire()
				return model.ExportCounts{}, e
			}
			if e := sink.Header(columns); e != nil {
				l.retire()
				return model.ExportCounts{}, internalExport("write export header", e)
			}
			header = true
		}
		values := r.Values()
		row := make([]any, len(values))
		for i, v := range values {
			row[i], e = l.cell(fields[i], v)
			if e != nil {
				l.retire()
				return model.ExportCounts{}, upstream(e)
			}
		}
		if e := sink.Row(row); e != nil {
			l.retire()
			return model.ExportCounts{}, internalExport("write export row", e)
		}
		if e := sink.Pace(ctx); e != nil {
			l.retire()
			return model.ExportCounts{}, internalExport("write export row", e)
		}
		n++
	}
	if unread {
		l.retire()
	} else {
		if _, e := r.Close(); e != nil {
			return model.ExportCounts{}, upstream(e)
		}
	}
	if !header {
		if e := sink.Header([]model.Column{}); e != nil {
			return model.ExportCounts{}, internalExport("write export header", e)
		}
	}
	if e := cfg.Check(); e != nil {
		return model.ExportCounts{}, e
	}
	counts, e := sink.Finish(ctx)
	if e != nil {
		return model.ExportCounts{}, internalExport("finish export file", e)
	}
	return counts, nil
}
func (d *Driver) ExportToPath(ctx context.Context, cfg model.Config, statement string, node *string, format model.ExportFormat, maxRows *uint64, dest string) (model.ExportCounts, error) {
	return exporter.ExportToPath(ctx, d, cfg, statement, node, format, maxRows, dest)
}

// PostgreSQL has no native import override in the source Driver implementation.
func (d *Driver) ImportRows(context.Context, model.Config, string, []string, [][]any, int, *string) (uint64, uint64, error) {
	return 0, 0, invalid("file import is not supported for this engine")
}
