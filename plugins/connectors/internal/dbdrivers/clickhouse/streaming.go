package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	ch "github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"
	"github.com/google/uuid"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

type streaming struct {
	connections *connections
	parser      sqlast.Parser
}

func (d *Driver) ExportReadOnlyHTTP(ctx context.Context, cfg model.Config, statement string, node *string, format model.ExportFormat, writer model.ExportWriter) (model.ExportCounts, error) {
	if transportFor(cfg) != transportHTTP || !boolParam(cfg, "__read_only_execution") {
		return model.ExportCounts{}, invalid("ClickHouse worker export requires HTTP read-only execution")
	}
	return d.ExportToWriter(ctx, cfg, statement, node, format, nil, writer)
}

func (s streaming) ExportToWriter(ctx context.Context, cfg model.Config, statement string, node *string, format model.ExportFormat, maximum *uint64, writer model.ExportWriter) (model.ExportCounts, error) {
	statement = strings.TrimSpace(statement)
	if statement == "" {
		return model.ExportCounts{}, invalid("clickhouse: empty statement")
	}
	class, e := sqlutil.ReadClassWithParser(ctx, s.parser, sqlutil.Clickhouse, statement)
	if e != nil {
		return model.ExportCounts{}, e
	}
	if !class.ReturnsRows() {
		return model.ExportCounts{}, invalid("export supports row-returning statements only")
	}
	run, cancel := cfg.Context(ctx)
	defer cancel()
	if e = cfg.Check(); e != nil {
		return model.ExportCounts{}, e
	}
	var database *string
	if node != nil {
		database = optionalString(strings.TrimSpace(*node))
	}
	if transportFor(cfg) == transportNative {
		return s.native(run, cfg, statement, database, format, maximum, writer)
	}
	if maximum != nil {
		return s.httpCapped(run, cfg, statement, database, format, *maximum, writer)
	}
	mapArrays := format == model.JSON || format == model.NDJSON
	conn, e := s.connections.httpConnection(run, cfg, queryOptions{
		Database: database, ID: uuid.NewString(), skipMapArrays: !mapArrays,
	})
	if e != nil {
		return model.ExportCounts{}, e
	}
	nativeFormat, ok := exporter.ClickHouseFormat(format)
	if !ok {
		nativeFormat = "JSONEachRow"
	}
	sql, e := outputFormatSQL(run, s.parser, statement, nativeFormat)
	if e != nil {
		return model.ExportCounts{}, e
	}
	response, e := conn.postStream(run, sql, format == model.JSON)
	if e != nil {
		if run.Err() != nil {
			conn.kill()
		}
		return model.ExportCounts{}, e
	}
	defer response.Body.Close()
	sink := exporter.NewSink(writer, model.NDJSON)
	e = decodeWindows(run, response.Body, response.Header.Get("Content-Encoding"), false, func(window []byte) (bool, error) {
		if e := sink.Raw(window); e != nil {
			return false, e
		}
		return true, sink.Pace(run)
	})
	if e != nil {
		_ = response.Body.Close()
		conn.kill()
		return model.ExportCounts{}, e
	}
	counts, e := sink.Finish(run)
	if e != nil {
		return model.ExportCounts{}, fmt.Errorf("finish export file: %w", e)
	}
	return counts, nil
}
func (s streaming) httpCapped(ctx context.Context, cfg model.Config, sql string, database *string, format model.ExportFormat, maximum uint64, writer model.ExportWriter) (model.ExportCounts, error) {
	conn, e := s.connections.httpConnection(ctx, cfg, queryOptions{Database: database, ID: uuid.NewString()})
	if e != nil {
		return model.ExportCounts{}, e
	}
	sql, e = outputFormatSQL(ctx, s.parser, sql, "JSONCompactEachRowWithNamesAndTypes")
	if e != nil {
		return model.ExportCounts{}, e
	}
	response, e := conn.postStream(ctx, sql, false)
	if e != nil {
		return model.ExportCounts{}, e
	}
	defer response.Body.Close()
	pending := []byte{}
	var names []string
	hasNames, header := false, false
	var rows uint64
	sink := exporter.NewSink(writer, format)
	e = decodeWindows(ctx, response.Body, response.Header.Get("Content-Encoding"), false, func(window []byte) (bool, error) {
		pending = append(pending, window...)
		consumed := 0
		for {
			offset := bytes.IndexByte(pending[consumed:], '\n')
			if offset < 0 {
				break
			}
			end := consumed + offset
			line := pending[consumed:end]
			consumed = end + 1
			if len(line) == 0 {
				continue
			}
			if !hasNames {
				if e := json.Unmarshal(line, &names); e != nil {
					return false, e
				}
				if names == nil {
					return false, fmt.Errorf("expected column name array")
				}
				hasNames = true
			} else if !header {
				var types []string
				if e := json.Unmarshal(line, &types); e != nil {
					return false, e
				}
				if types == nil {
					return false, fmt.Errorf("expected column type array")
				}
				columns := []model.Column{}
				for i, name := range names {
					if i >= len(types) {
						break
					}
					columns = append(columns, model.TypedColumn(name, types[i]))
				}
				if e := sink.Header(columns); e != nil {
					return false, e
				}
				header = true
			} else {
				row, e := losslessRow(line)
				if e != nil {
					return false, e
				}
				if e = sink.Row(row); e != nil {
					return false, e
				}
				rows++
			}
			if header && rows >= maximum {
				return false, sink.Pace(ctx)
			}
		}
		pending = append(pending[:0], pending[consumed:]...)
		if len(pending) > httpResponseByteCap {
			return false, fmt.Errorf("ClickHouse export row exceeds response byte limit")
		}
		return true, sink.Pace(ctx)
	})
	response.Body.Close()
	if e == nil && !(header && rows >= maximum) {
		if strings.Trim(string(pending), " \t\r\n\v\f") != "" {
			e = fmt.Errorf("ClickHouse export ended with an incomplete row")
		} else if !header {
			e = fmt.Errorf("ClickHouse export did not return column metadata")
		}
	}
	if rows >= maximum || e != nil {
		conn.spawnKill()
	}
	if e != nil {
		return model.ExportCounts{}, e
	}
	return sink.Finish(ctx)
}

var errExportCapped = errors.New("clickhouse: export row cap reached")

func (s streaming) native(ctx context.Context, cfg model.Config, sql string, database *string, format model.ExportFormat, maximum *uint64, writer model.ExportWriter) (model.ExportCounts, error) {
	scoped := cfg
	if database != nil {
		scoped.Database = database
	}
	client, e := nativeConnect(ctx, scoped)
	if e != nil {
		return model.ExportCounts{}, e
	}
	defer client.Close()
	if maximum != nil {
		injected, e := sqlutil.InjectRowLimitWithParser(ctx, s.parser, sql, *maximum, nil)
		if e != nil {
			return model.ExportCounts{}, e
		}
		sql = injected.SQL
	}
	id := uuid.NewString()
	location, e := time.LoadLocation(client.ServerInfo().Timezone)
	if e != nil {
		location = time.UTC
	}
	result := newNativeResult(location)
	sink := exporter.NewSink(writer, format)
	header := false
	var count uint64
	e = client.Do(ctx, ch.Query{AuxiliaryResult: newNativeResult(location), Body: "/* otto-query:" + id + " */\n" + sql, Result: result, OnResult: func(ctx context.Context, block proto.Block) error {
		if !header && len(result.Columns) > 0 {
			if e := sink.Header(result.Columns); e != nil {
				return e
			}
			header = true
		}
		for i := 0; i < block.Rows; i++ {
			if maximum != nil && count >= *maximum {
				break
			}
			if e := sink.Row(result.Row(i)); e != nil {
				return e
			}
			count++
		}
		if e := sink.Pace(ctx); e != nil {
			return e
		}
		if maximum != nil && count >= *maximum {
			return errExportCapped
		}
		return nil
	}})
	if errors.Is(e, errExportCapped) {
		client.Close()
		_ = s.connections.killNative(cfg, id)
	} else if e != nil {
		return model.ExportCounts{}, e
	}
	if !(maximum != nil && count >= *maximum) && client.IsClosed() {
		return model.ExportCounts{}, fmt.Errorf("clickhouse: native connection closed before result completed")
	}
	return sink.Finish(ctx)
}
