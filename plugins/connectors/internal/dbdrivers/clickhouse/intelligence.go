package clickhouse

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"golang.org/x/sync/errgroup"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/plan"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
)

type intelligence struct {
	queries catalogueQueries
	cache   *completion.Cache
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func exprMentions(expression, name string) bool {
	for _, token := range strings.FieldsFunc(expression, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '$')
	}) {
		if asciiLower(token) == asciiLower(name) {
			return true
		}
	}
	return false
}
func (c intelligence) buildSnapshot(ctx context.Context, cfg model.Config, db string) (*model.SchemaSnapshot, error) {
	dbSQL := "SELECT name FROM system.databases ORDER BY name"
	var dbs, tables, columns, indices rawRows
	if db == "" {
		var e error
		dbs, e = c.queries.rows(ctx, cfg, dbSQL, queryOptions{})
		if e != nil {
			return nil, e
		}
	} else {
		escaped := escape(db)
		group, run := errgroup.WithContext(ctx)
		group.Go(func() error { var e error; dbs, e = c.queries.rows(run, cfg, dbSQL, queryOptions{}); return e })
		group.Go(func() error {
			var e error
			tables, e = c.queries.rows(run, cfg, "SELECT name, engine FROM system.tables WHERE database = '"+escaped+"' ORDER BY name", queryOptions{})
			return e
		})
		group.Go(func() error {
			var e error
			columns, e = c.queries.rows(run, cfg, "SELECT table, name, type, is_in_primary_key FROM system.columns WHERE database = '"+escaped+"' ORDER BY table, position", queryOptions{})
			return e
		})
		group.Go(func() error {
			value, e := c.queries.rows(run, cfg, "SELECT table, expr FROM system.data_skipping_indices WHERE database = '"+escaped+"'", queryOptions{})
			if e == nil {
				indices = value
			}
			return nil
		})
		if e := group.Wait(); e != nil {
			return nil, e
		}
	}
	snap := &model.SchemaSnapshot{Databases: []string{}, Objects: []model.ObjectSnap{}, Routines: []model.RoutineSnap{}}
	for _, row := range dbs.Data {
		if len(row) > 0 {
			if name, ok := row[0].(string); ok {
				snap.Databases = append(snap.Databases, name)
			}
		}
	}
	expressions := map[string][]string{}
	for _, row := range indices.Data {
		table := asciiLower(rowString(row, 0))
		expressions[table] = append(expressions[table], rowString(row, 1))
	}
	fields := map[string][]model.FieldSnap{}
	for _, row := range columns.Data {
		table, name, ty := rowString(row, 0), rowString(row, 1), rowString(row, 2)
		rank := model.RankPlain
		if primaryCell(row, 3) || len(row) > 3 && row[3] == true {
			rank = model.RankPK
		} else {
			for _, expression := range expressions[asciiLower(table)] {
				if exprMentions(expression, name) {
					rank = model.RankIndex
					break
				}
			}
		}
		fields[table] = append(fields[table], model.FieldSnap{Name: name, Type: &ty, Rank: rank})
	}
	for _, row := range tables.Data {
		name := rowString(row, 0)
		kind := model.ObjTable
		if strings.Contains(rowString(row, 1), "View") {
			kind = model.ObjView
		}
		columns := fields[name]
		if columns == nil {
			columns = []model.FieldSnap{}
		}
		delete(fields, name)
		snap.Objects = append(snap.Objects, model.ObjectSnap{Name: name, Kind: kind, Fields: columns})
	}
	return snap, nil
}
func (c intelligence) Completion(ctx context.Context, cfg model.Config, request model.CompletionContext) (model.CompletionResponse, error) {
	scope := request.Database
	if scope == nil {
		scope = cfg.Database
	}
	database := stringValue(scope)
	snap, e := c.cache.SnapshotOrBuild(ctx, cfg.CacheKey(), database, func(ctx context.Context) (*model.SchemaSnapshot, error) { return c.buildSnapshot(ctx, cfg, database) })
	if e != nil {
		return model.CompletionResponse{}, e
	}
	return model.CompletionResponse{Items: c.AssembleCompletion(snap, request)}, nil
}
func (c intelligence) AssembleCompletion(snap *model.SchemaSnapshot, request model.CompletionContext) []model.CompletionItem {
	return completion.AssembleSQL(completion.AnalyzeSQL(request.Prefix, request.Suffix), snap, keywords, functions)
}
func (c intelligence) InvalidateCompletionCache(_ context.Context, cfg model.Config) {
	c.cache.Invalidate(cfg.CacheKey())
}
func (c intelligence) CachedCompletionSnapshot(cfg model.Config, scope string) *model.SchemaSnapshot {
	return c.cache.GetSnapshot(cfg.CacheKey(), scope)
}
func (c intelligence) QueryPlan(ctx context.Context, cfg model.Config, statement string, node *string) (model.DBQueryPlan, error) {
	statement = strings.TrimRight(strings.TrimSpace(statement), ";")
	if statement == "" {
		return model.DBQueryPlan{}, invalid("clickhouse: empty statement")
	}
	var database *string
	if node != nil {
		database = optionalString(strings.TrimSpace(*node))
	}
	options := queryOptions{Database: database}
	if rows, e := c.queries.rows(ctx, cfg, "EXPLAIN json = 1 "+statement, options); e == nil && len(rows.Data) > 0 && len(rows.Data[0]) > 0 {
		raw := rows.Data[0][0]
		valid := true
		if text, ok := raw.(string); ok {
			if _, validationError := serdejson.ParseValue([]byte(text)); validationError != nil {
				valid = false
			}
			decoder := json.NewDecoder(strings.NewReader(text))
			decoder.UseNumber()
			if e = decoder.Decode(&raw); e != nil {
				valid = false
			} else {
				var extra any
				if decoder.Decode(&extra) != io.EOF {
					valid = false
				}
			}
		}
		if valid {
			return model.DBQueryPlan{Engine: "clickhouse", Root: plan.FromClickHouseJSON(raw), Raw: raw}, nil
		}
	}
	rows, e := c.queries.rows(ctx, cfg, "EXPLAIN "+statement, options)
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	lines := []string{}
	for _, row := range rows.Data {
		if len(row) == 0 {
			continue
		}
		if s, ok := row[0].(string); ok {
			lines = append(lines, s)
		} else {
			value, e := json.Marshal(row[0])
			if e != nil {
				return model.DBQueryPlan{}, e
			}
			lines = append(lines, string(value))
		}
	}
	return model.DBQueryPlan{Engine: "clickhouse", Root: plan.FromClickHouseText(lines), Raw: lines}, nil
}
