package mysql

import (
	"context"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"strings"
	"sync"
)

func (c *catalog) searchObjects(ctx context.Context, cfg model.Config, req model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	q := "SELECT CAST(table_schema AS CHAR), CAST(table_name AS CHAR), CAST(table_type AS CHAR) FROM information_schema.tables WHERE LOWER(CAST(table_name AS CHAR)) LIKE LOWER(?) AND table_schema NOT IN ('information_schema','performance_schema','mysql','sys')"
	args := []any{"%" + req.Q + "%"}
	if !req.AllSchemas() {
		q += " AND table_schema = ?"
		db := ""
		if req.Schema != nil {
			db = *req.Schema
		}
		args = append(args, db)
	}
	limit := req.Capped()
	q += " ORDER BY table_schema, table_name LIMIT ?"
	args = append(args, int64(limit+1))
	data, e := c.query(ctx, cfg, q, args...)
	if e != nil {
		return model.ObjectSearchResult{}, e
	}
	out := model.ObjectSearchResult{Hits: []model.ObjectHit{}, Supported: true, Truncated: uint64(len(data.Rows)) > limit}
	schemas := map[string]bool{}
	for _, r := range data.Rows[:min(len(data.Rows), int(limit))] {
		if len(r) < 3 {
			continue
		}
		kind := model.NodeTable
		seg := "table"
		if strings.EqualFold(text(r[2]), "VIEW") {
			kind = model.NodeView
			seg = "view"
		}
		if !req.Wants(seg) {
			continue
		}
		db, name := text(r[0]), text(r[1])
		schemas[db] = true
		out.Hits = append(out.Hits, model.ObjectHit{Schema: db, Name: name, Kind: kind, Path: model.ParseNodePath("db:"+db).Child(seg, name).ID()})
	}
	out.Scanned = uint64(len(schemas))
	return out, nil
}

type catalogQuery struct {
	sql  string
	args []any
}

func (c *catalog) parallel(ctx context.Context, cfg model.Config, queries ...catalogQuery) ([]catalogData, []error) {
	out := make([]catalogData, len(queries))
	errs := make([]error, len(queries))
	var wg sync.WaitGroup
	for i, q := range queries {
		wg.Add(1)
		go func() { defer wg.Done(); out[i], errs[i] = c.query(ctx, cfg, q.sql, q.args...) }()
	}
	wg.Wait()
	return out, errs
}
func (c *catalog) schemaGraphBulk(ctx context.Context, cfg model.Config, schema string, maxTables int) (*model.SchemaGraph, error) {
	data, errs := c.parallel(ctx, cfg,
		catalogQuery{"SELECT CAST(table_name AS CHAR), CAST(table_type AS CHAR) FROM information_schema.tables WHERE table_schema = ? AND table_type IN ('BASE TABLE', 'VIEW') ORDER BY (table_type = 'VIEW'), table_name", []any{schema}},
		catalogQuery{"SELECT CAST(table_name AS CHAR), CAST(column_name AS CHAR), CAST(COALESCE(NULLIF(column_type, ''), data_type) AS CHAR), CAST(is_nullable AS CHAR), CAST(column_key AS CHAR) FROM information_schema.columns WHERE table_schema = ? ORDER BY table_name, ordinal_position", []any{schema}},
		catalogQuery{"SELECT CAST(kcu.table_name AS CHAR), CAST(kcu.constraint_name AS CHAR), CAST(kcu.column_name AS CHAR), CAST(kcu.referenced_table_schema AS CHAR), CAST(kcu.referenced_table_name AS CHAR), CAST(kcu.referenced_column_name AS CHAR) FROM information_schema.key_column_usage kcu JOIN information_schema.referential_constraints rc ON rc.constraint_schema = kcu.table_schema AND rc.constraint_name = kcu.constraint_name WHERE kcu.table_schema = ? AND kcu.referenced_table_name IS NOT NULL ORDER BY kcu.table_name, kcu.constraint_name, kcu.ordinal_position", []any{schema}})
	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}
	rels := []sqlutil.BulkRel{}
	cols := []sqlutil.BulkCol{}
	fks := []sqlutil.BulkFK{}
	parent := model.ParseNodePath("db:" + schema)
	for _, r := range data[0].Rows {
		if len(r) < 2 {
			continue
		}
		name := text(r[0])
		kind := model.NodeTable
		seg := "table"
		if strings.EqualFold(text(r[1]), "VIEW") {
			kind = model.NodeView
			seg = "view"
		}
		rels = append(rels, sqlutil.BulkRel{ID: parent.Child(seg, name).ID(), Name: name, Kind: kind})
	}
	for _, r := range data[1].Rows {
		if len(r) < 5 {
			continue
		}
		cols = append(cols, sqlutil.BulkCol{Table: text(r[0]), Name: text(r[1]), DataType: text(r[2]), Nullable: strings.EqualFold(text(r[3]), "YES"), PrimaryKey: text(r[4]) == "PRI"})
	}
	for _, r := range data[2].Rows {
		if len(r) < 6 || r[4] == nil || r[5] == nil {
			continue
		}
		fks = append(fks, sqlutil.BulkFK{Table: text(r[0]), Name: text(r[1]), Column: text(r[2]), RefSchema: stringPtr(r[3]), RefTable: text(r[4]), RefColumn: text(r[5])})
	}
	graph := sqlutil.AssembleBulkGraph(schema, rels, cols, nil, fks, maxTables)
	return &graph, nil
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
func (c *catalog) completionSnapshot(ctx context.Context, cfg model.Config, db string) (*model.SchemaSnapshot, error) {
	queries := []catalogQuery{{"SELECT CAST(schema_name AS CHAR) FROM information_schema.schemata ORDER BY schema_name", nil}}
	if db != "" {
		queries = append(queries,
			catalogQuery{"SELECT CAST(table_name AS CHAR), table_type FROM information_schema.tables WHERE table_schema = ? ORDER BY table_name", []any{db}},
			catalogQuery{"SELECT CAST(table_name AS CHAR), CAST(column_name AS CHAR), CAST(column_type AS CHAR) FROM information_schema.columns WHERE table_schema = ? ORDER BY table_name, ordinal_position", []any{db}},
			catalogQuery{"SELECT CAST(routine_name AS CHAR), CAST(routine_type AS CHAR) FROM information_schema.routines WHERE routine_schema = ? ORDER BY routine_name", []any{db}},
			catalogQuery{"SELECT CAST(table_name AS CHAR), CAST(column_name AS CHAR), CAST(index_name AS CHAR), non_unique FROM information_schema.statistics WHERE table_schema = ?", []any{db}})
	}
	data, errs := c.parallel(ctx, cfg, queries...)
	if errs[0] != nil {
		return nil, errs[0]
	}
	snap := &model.SchemaSnapshot{Databases: []string{}, Objects: []model.ObjectSnap{}, Routines: []model.RoutineSnap{}}
	for _, r := range data[0].Rows {
		snap.Databases = append(snap.Databases, text(r[0]))
	}
	if db == "" {
		return snap, nil
	}
	ranks := map[[2]string]model.Rank{}
	for _, r := range data[4].Rows {
		if len(r) < 4 {
			continue
		}
		rank := model.RankIndex
		if strings.EqualFold(text(r[2]), "PRIMARY") {
			rank = model.RankPK
		} else if number(r[3]) == 0 {
			rank = model.RankUnique
		}
		key := [2]string{asciiLower(text(r[0])), asciiLower(text(r[1]))}
		old, ok := ranks[key]
		if !ok || rank < old {
			ranks[key] = rank
		}
	}
	by := map[string][]model.FieldSnap{}
	order := []string{}
	for _, r := range data[2].Rows {
		if len(r) < 3 {
			continue
		}
		table, name := text(r[0]), text(r[1])
		rank, ok := ranks[[2]string{asciiLower(table), asciiLower(name)}]
		if !ok {
			rank = model.RankPlain
		}
		if _, ok := by[table]; !ok {
			order = append(order, table)
		}
		typ := text(r[2])
		by[table] = append(by[table], model.FieldSnap{Name: name, Type: &typ, Rank: rank})
	}
	for _, r := range data[1].Rows {
		if len(r) < 2 {
			continue
		}
		name := text(r[0])
		kind := model.ObjTable
		if strings.EqualFold(text(r[1]), "VIEW") {
			kind = model.ObjView
		}
		fields := by[name]
		if fields == nil {
			fields = []model.FieldSnap{}
		}
		snap.Objects = append(snap.Objects, model.ObjectSnap{Name: name, Kind: kind, Fields: fields})
		delete(by, name)
	}
	for _, name := range order {
		if fields, ok := by[name]; ok {
			snap.Objects = append(snap.Objects, model.ObjectSnap{Name: name, Kind: model.ObjTable, Fields: fields})
		}
	}
	for _, r := range data[3].Rows {
		if len(r) < 2 {
			continue
		}
		snap.Routines = append(snap.Routines, model.RoutineSnap{Name: text(r[0]), IsFunction: strings.EqualFold(text(r[1]), "FUNCTION")})
	}
	return snap, nil
}
