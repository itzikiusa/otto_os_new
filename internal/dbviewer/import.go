package dbviewer

import (
	"context"
	"fmt"
	"os"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbdrivers/model"
	"strings"
	"time"
)

const ImportMaxBytes int64 = 100 * 1024 * 1024

type ImportCounts struct {
	Rows    uint64 `json:"rows"`
	Batches uint64 `json:"batches"`
}

func (s *Service) ImportFromPath(ctx context.Context, id, user, path string, format importer.Format, table string, batchSize int, confirm bool) (ImportCounts, error) {
	return s.importFile(ctx, id, user, path, format, table, nil, batchSize, confirm, true)
}

func (s *Service) ImportFromPathInNode(ctx context.Context, id, user, path string, format importer.Format, table string, node *string, batchSize int, confirm bool) (ImportCounts, error) {
	return s.importFile(ctx, id, user, path, format, table, node, batchSize, confirm, true)
}

func (s *Service) ImportFromUpload(ctx context.Context, id, user, path string, format importer.Format, table string, node *string, batchSize int, confirm bool) (ImportCounts, error) {
	return s.importFile(ctx, id, user, path, format, table, node, batchSize, confirm, false)
}

func (s *Service) importFile(ctx context.Context, id, user, path string, format importer.Format, table string, node *string, batchSize int, confirm, requireLocalPath bool) (ImportCounts, error) {
	owned, release, e := s.AdmitOperation(ctx)
	if e != nil {
		return ImportCounts{}, e
	}
	defer release()
	ctx = owned
	node = canonicalNode(node)
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return ImportCounts{}, e
	}
	if requireLocalPath {
		if e = s.access.requireLocalPathUser(ctx, c, user); e != nil {
			return ImportCounts{}, e
		}
	}
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return ImportCounts{}, core.Error{Kind: core.Invalid, Detail: "connection is not a browsable database"}
	}
	if engine == model.Redis {
		return ImportCounts{}, core.Error{Kind: core.Invalid, Detail: "file import is not supported for redis"}
	}
	if e = s.Authorize(ctx, id, user, node, "db_data"); e != nil {
		return ImportCounts{}, e
	}
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return ImportCounts{}, e
	}
	if snap.policy.Mode == access.Enforced && engine != model.Mysql && engine != model.Postgres {
		return ImportCounts{}, core.Error{Kind: core.Forbidden, Detail: "native_scope_required: restricted imports are unsupported for this engine; configure an administrator-provisioned restricted credential profile"}
	}
	meta, e := os.Stat(path)
	if e != nil {
		return ImportCounts{}, core.Error{Kind: core.Invalid, Detail: "read import file: " + e.Error()}
	}
	if meta.Size() > ImportMaxBytes {
		return ImportCounts{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("import file is %d bytes — larger than the %d MiB import cap; split the file or load it with the engine's native bulk loader", meta.Size(), ImportMaxBytes/(1024*1024))}
	}
	bytes, e := os.ReadFile(path)
	if e != nil {
		return ImportCounts{}, core.Error{Kind: core.Invalid, Detail: "read import file: " + e.Error()}
	}
	parseRows := importer.ParseRows
	if engine == model.Clickhouse {
		parseRows = importer.ParseClickHouseRows
	}
	parsed, e := parseRows(format, bytes)
	if e != nil {
		return ImportCounts{}, core.Error{Kind: core.Invalid, Detail: e.Error()}
	}
	switch engine {
	case model.Mysql, model.Postgres, model.Clickhouse:
		return s.importSQL(ctx, id, user, table, node, engine, parsed, batchSize, confirm)
	case model.Mongodb:
		request := model.QueryRequest{Statement: "db." + table + ".insertMany([])", Node: node, ConfirmWrite: confirm}
		current, e := s.connections.Get(ctx, id)
		if e != nil {
			return ImportCounts{}, e
		}
		if e = guardWrite(ctx, s.parser, current, request); e != nil {
			return ImportCounts{}, e
		}
		rows := parsed.Rows
		if format == importer.CSV || format == importer.TSV {
			rows = make([][]any, len(parsed.Rows))
			for i, row := range parsed.Rows {
				rows[i] = make([]any, len(row))
				for j, cell := range row {
					rows[i][j] = importer.CoerceScalar(cell)
				}
			}
		}
		if e = s.Authorize(ctx, id, user, node, "db_data"); e != nil {
			return ImportCounts{}, e
		}
		r, e := s.resolve(ctx, id, user, accessChild(node), "db_data", false)
		if e != nil {
			return ImportCounts{}, e
		}
		defer r.release()
		currentSnap, e := s.accessSnapshot(ctx, id)
		if e != nil {
			return ImportCounts{}, e
		}
		if e = s.access.verifyNative(ctx, currentSnap.connection, currentSnap.policy, user, r.profileID, r.driver, r.config); e != nil {
			return ImportCounts{}, e
		}
		counts, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) (ImportCounts, error) {
			inserted, batches, err := r.driver.ImportRows(run, r.config, table, parsed.Columns, rows, batchSize, node)
			return ImportCounts{inserted, batches}, err
		})
		if e != nil {
			return ImportCounts{}, e
		}
		_ = s.repository.AddHistory(ctx, id, user, fmt.Sprintf("import %d document(s) → %s", counts.Rows, table), true, 0, int64(counts.Rows), nil)
		return counts, nil
	}
	return ImportCounts{}, core.Error{Kind: core.Invalid, Detail: "connection is not a browsable database"}
}
func (s *Service) importSQL(ctx context.Context, id, user, table string, node *string, engine model.Engine, parsed importer.Table, batchSize int, confirm bool) (ImportCounts, error) {
	flavor := importer.Mysql
	if engine == model.Postgres {
		flavor = importer.Postgres
	} else if engine == model.Clickhouse {
		flavor = importer.Clickhouse
	}
	started := time.Now()
	counts := ImportCounts{}
	var failure error
	batchSize = max(1, batchSize)
	if len(parsed.Columns) > 0 {
		for start := 0; start < len(parsed.Rows); start += batchSize {
			statement, e := importer.BuildInsertBatch(table, parsed.Columns, parsed.Rows[start:min(start+batchSize, len(parsed.Rows))], flavor)
			if e != nil {
				failure = core.Error{Kind: core.Invalid, Detail: e.Error()}
				break
			}
			result, e := s.runWith(ctx, id, user, model.QueryRequest{Statement: statement, Node: node, ConfirmWrite: confirm}, false, false)
			if e != nil {
				failure = e
				break
			}
			if result.RowsAffected != nil {
				counts.Rows += *result.RowsAffected
			}
			counts.Batches++
		}
	}
	refused := failure != nil && strings.Contains(failure.Error(), strings.TrimRight(WriteBlockedPrefix, " \t\r\n"))
	if counts.Batches > 0 || failure != nil && !refused {
		var detail *string
		if failure != nil {
			message := failure.Error()
			detail = &message
		}
		_ = s.repository.AddHistory(ctx, id, user, fmt.Sprintf("import %d row(s) in %d batch(es) → %s", counts.Rows, counts.Batches, table), failure == nil, time.Since(started).Milliseconds(), int64(counts.Rows), detail)
	}
	if failure != nil {
		return ImportCounts{}, failure
	}
	return counts, nil
}
