package postgres

import (
	"context"
	"strings"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// MaxExportRowFrame caps each JSON message on the private exporter socket.
const MaxExportRowFrame = 256 * 1024

type ExportRowResult struct {
	Admitted bool   `json:"admitted"`
	Rows     uint64 `json:"rows"`
}

// StreamExportRows runs the accepted description on the same read-only
// checkout, holding its transaction and search path through the last row.
// A successful non-admission means PostgreSQL Describe did not execute SQL.
func (d *Driver) StreamExportRows(
	ctx context.Context,
	cfg model.Config,
	statement string,
	node *string,
	maxRows *uint64,
	columns func([]string) error,
	row func([]any) error,
) (ExportRowResult, error) {
	statement = strings.TrimSpace(statement)
	if !returnsRows(statement) {
		return ExportRowResult{}, invalid("export supports row-returning statements only")
	}
	if err := cfg.Check(); err != nil {
		return ExportRowResult{}, err
	}
	ctx, done := cfg.Context(ctx)
	defer done()
	l, err := d.lease(ctx, cfg)
	if err != nil {
		return ExportRowResult{}, err
	}
	defer l.release()

	if _, err := l.simple(ctx, "BEGIN READ ONLY"); err != nil {
		l.retire()
		return ExportRowResult{}, err
	}
	defer l.rollback()
	if _, err := l.simple(ctx, searchPathSQL(trimNode(node))); err != nil {
		return ExportRowResult{}, err
	}
	pg := l.conn.PgConn()
	if pg.ParameterStatus("server_encoding") != "UTF8" || pg.ParameterStatus("client_encoding") != "UTF8" {
		return ExportRowResult{}, ctx.Err()
	}
	description, err := pg.Prepare(ctx, "", statement, nil)
	if err != nil {
		return ExportRowResult{}, upstream(err)
	}
	names, accepted := boundedExportColumns(description)
	if !accepted {
		return ExportRowResult{}, ctx.Err()
	}
	if err := columns(names); err != nil {
		return ExportRowResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExportRowResult{}, err
	}

	reader := pg.ExecStatement(ctx, description, nil, nil, []int16{pgtype.BinaryFormatCode})
	// On a row cap, lost consumer, or cancelled read, never drain arbitrary
	// user rows into a pool checkout. The native key on this loan cancels
	// only its own backend. A connection PGX already closed cancels itself.
	drained := false
	defer func() {
		if !drained {
			if !pg.IsClosed() {
				cancel := context.WithoutCancel(ctx)
				bounded, done := context.WithTimeout(cancel, time.Second)
				_ = pg.CancelRequest(bounded)
				done()
			}
			l.retire()
		}
	}()

	result := ExportRowResult{Admitted: true}
	fields := reader.FieldDescriptions()
	for reader.NextRow() {
		if maxRows != nil && result.Rows >= *maxRows {
			return result, nil
		}
		raw := reader.Values()
		if len(fields) != len(names) || len(raw) != len(names) {
			return ExportRowResult{}, invalid("PostgreSQL export columns changed during execution")
		}
		values := make([]any, len(raw))
		for i := range raw {
			values[i], err = l.cell(fields[i], raw[i])
			if err != nil {
				return ExportRowResult{}, upstream(err)
			}
		}
		if err := row(values); err != nil {
			return ExportRowResult{}, err
		}
		result.Rows++
	}
	if _, err := reader.Close(); err != nil {
		return ExportRowResult{}, upstream(err)
	}
	drained = true
	return result, cfg.Check()
}

func boundedExportColumns(description *pgconn.StatementDescription) ([]string, bool) {
	if len(description.ParamOIDs) != 0 || len(description.Fields) == 0 {
		return nil, false
	}
	names := make([]string, 0, len(description.Fields))
	rowBytes := int64(2)
	headerBytes := int64(2)
	for _, field := range description.Fields {
		headerBytes += 3 + 6*int64(len(field.Name))
		switch field.DataTypeOID {
		case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID:
			// Includes the optional string quotes used for unsafe JS int64.
			rowBytes += 24
		case pgtype.BoolOID:
			rowBytes += 6
		case pgtype.VarcharOID:
			// PostgreSQL's typmod includes a four-byte header; a negative
			// typmod is an unbounded string which stays on the native path.
			if field.TypeModifier <= 4 {
				return nil, false
			}
			rowBytes += 3 + 6*int64(field.TypeModifier-4)
		default:
			return nil, false
		}
		if rowBytes > MaxExportRowFrame || headerBytes > MaxExportRowFrame {
			return nil, false
		}
		names = append(names, field.Name)
	}
	return names, true
}
