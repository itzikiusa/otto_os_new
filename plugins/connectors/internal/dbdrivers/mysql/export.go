package mysql

import (
	"context"
	"database/sql/driver"
	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"io"
	"strings"
	"time"
)

func exportError(stage string, e error) error {
	return core.Error{Kind: core.Internal, Detail: stage + ": " + e.Error()}
}
func (c *catalog) export(ctx context.Context, parser sqlast.Parser, cfg model.Config, statement string, node *string, format model.ExportFormat, maxRows *uint64, w model.ExportWriter) (model.ExportCounts, error) {
	statement = strings.TrimSpace(statement)
	if statement == "" {
		return model.ExportCounts{}, invalid("empty statement")
	}
	if len(sqlutil.SplitStatements(statement, sqlutil.Mysql)) != 1 {
		return model.ExportCounts{}, invalid("export requires one row-returning statement")
	}
	route, e := sqlutil.ReadClassWithParser(ctx, parser, sqlutil.Mysql, statement)
	if e != nil {
		return model.ExportCounts{}, upstream(e)
	}
	if !route.ReturnsRows() {
		return model.ExportCounts{}, invalid("export supports row-returning statements only")
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	lease, e := c.p.lease(ctx, cfg)
	if e != nil {
		return model.ExportCounts{}, e
	}
	defer lease.Close()
	session, e := acquireScoped(ctx, lease, effectiveDB(trimmedNode(node), cfg), nil)
	if e != nil {
		return model.ExportCounts{}, e
	}
	defer session.Close()
	session.Retire = maxRows != nil || sqlutil.LeavesSessionState(statement)
	if _, e = session.Conn.ExecContext(ctx, "START TRANSACTION READ ONLY"); e != nil {
		return model.ExportCounts{}, upstream(e)
	}
	unread := false
	defer func() {
		if !unread {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if _, e := session.Conn.ExecContext(cleanup, "ROLLBACK"); e != nil {
				session.Retire = true
			}
		}
	}()
	sink := exporter.NewSink(w, format)
	header := false
	count := uint64(0)
	e = session.Conn.Raw(func(raw any) error {
		rows, err := raw.(driver.QueryerContext).QueryContext(ctx, statement, nil)
		if err != nil {
			return upstream(err)
		}
		defer func() {
			if unread {
				if conn, ok := raw.(driver.Conn); ok {
					_ = conn.Close()
				}
			}
			_ = rows.Close()
		}()
		for {
			names := rows.Columns()
			columns := make([]model.Column, len(names))
			types := make([]string, len(names))
			fields := make([]native.NativeColumnMetadata, len(names))
			if len(names) > 0 {
				meta, ok := rows.(interface {
					NativeColumnMetadata(int) (native.NativeColumnMetadata, bool)
				})
				if !ok {
					unread = true
					return invalid("native MySQL exact column metadata unavailable")
				}
				for i, name := range names {
					m, ok := meta.NativeColumnMetadata(i)
					if !ok {
						unread = true
						return invalid("native MySQL column metadata index unavailable")
					}
					fields[i] = m
					typ, e := sourceColumnType(m)
					if e != nil {
						unread = true
						return upstream(e)
					}
					types[i] = typ
					columns[i] = resultColumn(name, typ, m)
				}
				if !header {
					if e := sink.Header(columns); e != nil {
						unread = true
						return exportError("write export header", e)
					}
					header = true
				}
			}
			for {
				values := make([]driver.Value, len(names))
				err = rows.Next(values)
				if err == io.EOF {
					break
				}
				if err != nil {
					return upstream(err)
				}
				if maxRows != nil && count >= *maxRows {
					unread = true
					return nil
				}
				cells := make([]any, len(values))
				for i, v := range values {
					cells[i] = decodeNativeCell(types[i], v, fields[i])
				}
				if e := sink.Row(cells); e != nil {
					unread = true
					return exportError("write export row", e)
				}
				if e := sink.Pace(ctx); e != nil {
					unread = true
					return exportError("write export row", e)
				}
				count++
			}
			sets, ok := rows.(driver.RowsNextResultSet)
			if !ok || !sets.HasNextResultSet() {
				break
			}
			if e := sets.NextResultSet(); e != nil {
				if e != io.EOF {
					return upstream(e)
				}
				break
			}
		}
		return nil
	})
	if unread {
		session.Retire = true
	}
	if e != nil {
		return model.ExportCounts{}, e
	}
	if !header {
		if e = sink.Header(nil); e != nil {
			return model.ExportCounts{}, exportError("write export header", e)
		}
	}
	counts, e := sink.Finish(ctx)
	if e != nil {
		return model.ExportCounts{}, exportError("finish export file", e)
	}
	return counts, nil
}
