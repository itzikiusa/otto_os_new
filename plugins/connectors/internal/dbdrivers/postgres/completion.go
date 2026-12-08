package postgres

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func (d *Driver) Completion(ctx context.Context, cfg model.Config, request model.CompletionContext) (model.CompletionResponse, error) {
	if err := cfg.Check(); err != nil {
		return model.CompletionResponse{}, err
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	scope := "public"
	if request.Database != nil && *request.Database != "" {
		scope = *request.Database
	}
	snap, err := d.completions.SnapshotOrBuild(ctx, cfg.CacheKey(), scope, func(ctx context.Context) (*model.SchemaSnapshot, error) { return d.buildSnapshot(ctx, cfg, scope) })
	if err != nil {
		return model.CompletionResponse{}, err
	}
	return model.CompletionResponse{Items: d.AssembleCompletion(snap, request)}, cfg.Check()
}
func (d *Driver) InvalidateCompletionCache(_ context.Context, cfg model.Config) {
	d.completions.Invalidate(cfg.CacheKey())
}
func (d *Driver) CachedCompletionSnapshot(cfg model.Config, scope string) *model.SchemaSnapshot {
	return d.completions.GetSnapshot(cfg.CacheKey(), scope)
}
func (d *Driver) AssembleCompletion(snap *model.SchemaSnapshot, request model.CompletionContext) []model.CompletionItem {
	return completion.AssembleSQL(completion.AnalyzeSQL(request.Prefix, request.Suffix), snap, keywords, functions)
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

func (d *Driver) buildSnapshot(ctx context.Context, cfg model.Config, schema string) (*model.SchemaSnapshot, error) {
	snap := &model.SchemaSnapshot{Databases: []string{}, Objects: []model.ObjectSnap{}, Routines: []model.RoutineSnap{}}
	err := d.query(ctx, cfg, sqlCompletionSchemas, nil, func(rows pgx.Rows) error {
		var s string
		if e := rows.Scan(&s); e != nil {
			return e
		}
		snap.Databases = append(snap.Databases, s)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if schema == "" {
		return snap, nil
	}
	type relation struct{ name, kind string }
	type col struct{ table, name, typ string }
	type ranked struct {
		table, name     string
		primary, unique bool
	}
	var tables []relation
	var cols []col
	var routines []model.RoutineSnap
	var ranks []ranked
	var wg sync.WaitGroup
	for _, build := range []func(){
		func() {
			var values []relation
			e := d.query(ctx, cfg, sqlCompletionTables, []any{schema}, func(r pgx.Rows) error {
				var v relation
				if e := r.Scan(&v.name, &v.kind); e != nil {
					return e
				}
				values = append(values, v)
				return nil
			})
			if e == nil {
				tables = values
			}
		},
		func() {
			var values []col
			e := d.query(ctx, cfg, sqlCompletionColumns, []any{schema}, func(r pgx.Rows) error {
				var v col
				if e := r.Scan(&v.table, &v.name, &v.typ); e != nil {
					return e
				}
				values = append(values, v)
				return nil
			})
			if e == nil {
				cols = values
			}
		},
		func() {
			var values []model.RoutineSnap
			e := d.query(ctx, cfg, sqlCompletionRoutines, []any{schema}, func(r pgx.Rows) error {
				var name, kind string
				if e := r.Scan(&name, &kind); e != nil {
					return e
				}
				values = append(values, model.RoutineSnap{Name: name, IsFunction: kind != "p"})
				return nil
			})
			if e == nil {
				routines = values
			}
		},
		func() {
			var values []ranked
			e := d.query(ctx, cfg, sqlCompletionRanks, []any{schema}, func(r pgx.Rows) error {
				var v ranked
				if e := r.Scan(&v.table, &v.name, &v.primary, &v.unique); e != nil {
					return e
				}
				values = append(values, v)
				return nil
			})
			if e == nil {
				ranks = values
			}
		},
	} {
		wg.Add(1)
		go func(f func()) { defer wg.Done(); f() }(build)
	}
	wg.Wait()
	rank := map[[2]string]model.Rank{}
	for _, r := range ranks {
		value := model.RankIndex
		if r.primary {
			value = model.RankPK
		} else if r.unique {
			value = model.RankUnique
		}
		key := [2]string{asciiLower(r.table), asciiLower(r.name)}
		old, ok := rank[key]
		if !ok || value < old {
			rank[key] = value
		}
	}
	fields := map[string][]model.FieldSnap{}
	var order []string
	for _, c := range cols {
		if _, ok := fields[c.table]; !ok {
			order = append(order, c.table)
		}
		r, ok := rank[[2]string{asciiLower(c.table), asciiLower(c.name)}]
		if !ok {
			r = model.RankPlain
		}
		typ := c.typ
		fields[c.table] = append(fields[c.table], model.FieldSnap{Name: c.name, Type: &typ, Rank: r})
	}
	for _, t := range tables {
		kind := model.ObjTable
		if asciiLower(t.kind) == "view" {
			kind = model.ObjView
		}
		f := fields[t.name]
		if f == nil {
			f = []model.FieldSnap{}
		}
		snap.Objects = append(snap.Objects, model.ObjectSnap{Name: t.name, Kind: kind, Fields: f})
		delete(fields, t.name)
	}
	for _, name := range order {
		if f, ok := fields[name]; ok {
			snap.Objects = append(snap.Objects, model.ObjectSnap{Name: name, Kind: model.ObjTable, Fields: f})
		}
	}
	if routines != nil {
		snap.Routines = routines
	}
	return snap, nil
}
