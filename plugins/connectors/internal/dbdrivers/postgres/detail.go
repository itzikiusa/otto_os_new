package postgres

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
)

func (d *Driver) SearchObjects(ctx context.Context, cfg model.Config, req model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	limit := req.Capped()
	sql := sqlSearchBase
	args := []any{"%" + req.Q + "%", int64(limit + 1)}
	if !req.AllSchemas() {
		sql += " AND n.nspname = $3"
		schema := ""
		if req.Schema != nil {
			schema = *req.Schema
		}
		args = append(args, schema)
	}
	sql += " ORDER BY n.nspname, c.relname LIMIT $2"
	type hit struct{ schema, name, kind string }
	rows := []hit{}
	err := d.query(ctx, cfg, sql, args, func(row pgx.Rows) error {
		var h hit
		if err := row.Scan(&h.schema, &h.name, &h.kind); err != nil {
			return err
		}
		rows = append(rows, h)
		return nil
	})
	if err != nil {
		return model.ObjectSearchResult{}, err
	}
	out := model.ObjectSearchResult{Hits: []model.ObjectHit{}, Supported: true, Truncated: uint64(len(rows)) > limit}
	schemas := map[string]bool{}
	for _, row := range rows[:min(uint64(len(rows)), limit)] {
		kind, seg, label := model.NodeTable, "table", "table"
		if row.kind == "v" || row.kind == "m" {
			kind, seg, label = model.NodeView, "view", "view"
		}
		if !req.Wants(label) {
			continue
		}
		schemas[row.schema] = true
		out.Hits = append(out.Hits, model.ObjectHit{Schema: row.schema, Name: row.name, Kind: kind, Path: model.ParseNodePath("db:"+row.schema).Child(seg, row.name).ID()})
	}
	out.Scanned = uint64(len(schemas))
	return out, nil
}

func (d *Driver) ObjectDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	if path.Get("function") != nil {
		return d.functionDetail(ctx, cfg, path)
	}
	schema := path.Get("db")
	if schema == nil {
		return model.ObjectDetail{}, invalid("object_detail: path has no schema segment")
	}
	name, kind, view := path.Get("table"), model.NodeTable, false
	if v := path.Get("view"); v != nil {
		name, kind, view = v, model.NodeView, true
	} else if v := path.Get("matview"); v != nil {
		name, kind, view = v, model.NodeView, true
	}
	if name == nil {
		return model.ObjectDetail{}, invalid("object_detail: path has no table/view segment")
	}
	out := model.NewObjectDetail(*name, kind)
	args := []any{*schema, *name}
	var columnsErr error
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		columnsErr = d.query(ctx, cfg, sqlDetailColumns, args, func(row pgx.Rows) error {
			var c model.ColumnDef
			if err := row.Scan(&c.Name, &c.DataType, &c.Nullable, &c.Default); err != nil {
				return err
			}
			out.Columns = append(out.Columns, c)
			return nil
		})
	}()
	go func() {
		defer wg.Done()
		_ = d.query(ctx, cfg, sqlPrimaryKey, args, func(row pgx.Rows) error {
			var col string
			if err := row.Scan(&col); err != nil {
				return err
			}
			out.PrimaryKey = append(out.PrimaryKey, col)
			return nil
		})
	}()
	go func() { defer wg.Done(); out.Indexes, _ = d.indexes(ctx, cfg, *schema, *name) }()
	go func() { defer wg.Done(); out.ForeignKeys, _ = d.foreignKeys(ctx, cfg, *schema, *name) }()
	var viewDDL *string
	if view {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var def string
			if d.scalar(ctx, cfg, sqlViewDDL, args, &def) == nil {
				kw := "VIEW"
				if path.Get("matview") != nil {
					kw = "MATERIALIZED VIEW"
				}
				value := fmt.Sprintf("CREATE %s %s.%s AS\n%s", kw, quoteIdent(*schema), quoteIdent(*name), def)
				viewDDL = &value
			}
		}()
	}
	wg.Wait()
	if columnsErr != nil {
		return model.ObjectDetail{}, columnsErr
	}
	if out.Indexes == nil {
		out.Indexes = []model.IndexDef{}
	}
	if out.ForeignKeys == nil {
		out.ForeignKeys = []model.ForeignKey{}
	}
	pk := map[string]bool{}
	for _, key := range out.PrimaryKey {
		pk[key] = true
	}
	for i := range out.Columns {
		if pk[out.Columns[i].Name] {
			value := "PRI"
			out.Columns[i].Key = &value
		}
	}
	if view {
		out.DDL = viewDDL
	} else {
		value := d.tableDDL(ctx, cfg, *schema, *name, out.Columns)
		out.DDL = &value
	}
	return out, cfg.Check()
}

func (d *Driver) ObjectDetailWithOpts(ctx context.Context, cfg model.Config, path model.NodePath, approx bool) (model.ObjectDetail, error) {
	out, err := d.ObjectDetail(ctx, cfg, path)
	if err != nil || !approx || out.Kind != model.NodeTable {
		return out, err
	}
	schema, table := path.Get("db"), path.Get("table")
	if schema == nil || table == nil {
		return out, nil
	}
	var estimate float64
	if d.scalar(ctx, cfg, sqlEstimateRows, []any{*schema, *table}, &estimate) == nil && estimate >= 0 {
		value := int64(math.MaxInt64)
		if estimate < float64(math.MaxInt64) {
			value = int64(estimate)
		}
		out.RowCount = &value
	}
	return out, cfg.Check()
}

func (d *Driver) indexes(ctx context.Context, cfg model.Config, schema, table string) ([]model.IndexDef, error) {
	out := []model.IndexDef{}
	positions := map[string]int{}
	err := d.query(ctx, cfg, sqlIndexes, []any{schema, table}, func(row pgx.Rows) error {
		var name, method string
		var unique bool
		var def, column *string
		var ordinal int32
		if err := row.Scan(&name, &unique, &method, &def, &column, &ordinal); err != nil {
			return err
		}
		position, ok := positions[name]
		if !ok {
			position = len(out)
			positions[name] = position
			entry := model.IndexDef{Name: name, Columns: []string{}, Unique: unique, Method: &method}
			if def != nil {
				entry.Definition = *def
			}
			out = append(out, entry)
		}
		if column != nil {
			out[position].Columns = append(out[position].Columns, *column)
		}
		return nil
	})
	return out, err
}

func (d *Driver) foreignKeys(ctx context.Context, cfg model.Config, schema, table string) ([]model.ForeignKey, error) {
	out := []model.ForeignKey{}
	positions := map[string]int{}
	err := d.query(ctx, cfg, sqlForeignKeys, []any{schema, table}, func(row pgx.Rows) error {
		var name, column, refSchema, refTable, refColumn string
		var ordinal int32
		if err := row.Scan(&name, &column, &refSchema, &refTable, &refColumn, &ordinal); err != nil {
			return err
		}
		position, ok := positions[name]
		if !ok {
			position = len(out)
			positions[name] = position
			out = append(out, model.ForeignKey{Name: name, Columns: []string{}, RefSchema: &refSchema, RefTable: refTable, RefColumns: []string{}})
		}
		out[position].Columns = append(out[position].Columns, column)
		out[position].RefColumns = append(out[position].RefColumns, refColumn)
		return nil
	})
	return out, err
}

func (d *Driver) tableDDL(ctx context.Context, cfg model.Config, schema, table string, columns []model.ColumnDef) string {
	lines := make([]string, len(columns))
	for i, c := range columns {
		line := "    " + quoteIdent(c.Name) + " " + c.DataType
		if !c.Nullable {
			line += " NOT NULL"
		}
		if c.Default != nil {
			line += " DEFAULT " + *c.Default
		}
		lines[i] = line
	}
	out := "CREATE TABLE " + quoteIdent(schema) + "." + quoteIdent(table) + " (\n" + strings.Join(lines, ",\n")
	_ = d.query(ctx, cfg, sqlConstraintsDDL, []any{schema, table}, func(row pgx.Rows) error {
		var name, def string
		if err := row.Scan(&name, &def); err != nil {
			return err
		}
		out += ",\n    CONSTRAINT " + quoteIdent(name) + " " + def
		return nil
	})
	out += "\n);"
	_ = d.query(ctx, cfg, sqlSecondaryIndexesDDL, []any{schema, table}, func(row pgx.Rows) error {
		var def string
		if err := row.Scan(&def); err != nil {
			return err
		}
		out += "\n" + def + ";"
		return nil
	})
	return out
}

func (d *Driver) functionDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	schema, name := path.Get("db"), path.Get("function")
	if schema == nil {
		return model.ObjectDetail{}, invalid("function_detail: path has no schema segment")
	}
	if name == nil {
		return model.ObjectDetail{}, invalid("function_detail: path has no function segment")
	}
	out := model.NewObjectDetail(*name, model.NodeFunction)
	found := false
	err := d.query(ctx, cfg, sqlFunctionMeta, []any{*schema, *name}, func(row pgx.Rows) error {
		if found {
			return nil
		}
		found = true
		var args, result string
		if err := row.Scan(&args, &result); err != nil {
			return err
		}
		for _, arg := range strings.Split(args, ",") {
			arg = strings.TrimSpace(arg)
			if arg == "" {
				continue
			}
			name, kind := "(arg)", arg
			if at := strings.IndexFunc(arg, unicode.IsSpace); at >= 0 {
				name, kind = arg[:at], strings.TrimSpace(arg[at:])
			}
			extra := "IN"
			out.Columns = append(out.Columns, model.ColumnDef{Name: name, DataType: kind, Nullable: true, Extra: &extra})
		}
		extra := "RETURNS"
		out.Columns = append(out.Columns, model.ColumnDef{Name: "(returns)", DataType: result, Nullable: true, Extra: &extra})
		return nil
	})
	if err != nil {
		return model.ObjectDetail{}, err
	}
	var ddl string
	if d.scalar(ctx, cfg, sqlFunctionDDL, []any{*schema, *name}, &ddl) == nil {
		out.DDL = &ddl
	}
	return out, cfg.Check()
}

func (d *Driver) SchemaGraphBulk(ctx context.Context, cfg model.Config, schema string, maxTables int) (*model.SchemaGraph, error) {
	var relations []sqlutil.BulkRel
	var columns []sqlutil.BulkCol
	var primaryKeys [][2]string
	var foreignKeys []sqlutil.BulkFK
	var errs [3]error
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		errs[0] = d.query(ctx, cfg, sqlGraphRelations, []any{schema}, func(row pgx.Rows) error {
			var name, kind string
			if err := row.Scan(&name, &kind); err != nil {
				return err
			}
			node, segment := model.NodeTable, "table"
			if kind == "v" {
				node, segment = model.NodeView, "view"
			} else if kind == "m" {
				node, segment = model.NodeView, "matview"
			}
			relations = append(relations, sqlutil.BulkRel{ID: model.ParseNodePath("db:"+schema).Child(segment, name).ID(), Name: name, Kind: node})
			return nil
		})
	}()
	go func() {
		defer wg.Done()
		errs[1] = d.query(ctx, cfg, sqlGraphColumns, []any{schema}, func(row pgx.Rows) error {
			var col sqlutil.BulkCol
			if err := row.Scan(&col.Table, &col.Name, &col.DataType, &col.Nullable); err != nil {
				return err
			}
			columns = append(columns, col)
			return nil
		})
	}()
	go func() {
		defer wg.Done()
		errs[2] = d.query(ctx, cfg, sqlGraphConstraints, []any{schema}, func(row pgx.Rows) error {
			var table, name, kind, column string
			var refSchema, refTable, refColumn *string
			if err := row.Scan(&table, &name, &kind, &column, &refSchema, &refTable, &refColumn); err != nil {
				return err
			}
			if kind == "p" {
				primaryKeys = append(primaryKeys, [2]string{table, column})
			} else if refTable != nil && refColumn != nil {
				foreignKeys = append(foreignKeys, sqlutil.BulkFK{Table: table, Name: name, Column: column, RefSchema: refSchema, RefTable: *refTable, RefColumn: *refColumn})
			}
			return nil
		})
	}()
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	graph := sqlutil.AssembleBulkGraph(schema, relations, columns, primaryKeys, foreignKeys, maxTables)
	return &graph, cfg.Check()
}
