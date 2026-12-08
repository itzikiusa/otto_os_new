package mysql

import (
	"context"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const columnDetailSQL = "SELECT CAST(column_name AS CHAR) AS column_name, CAST(data_type AS CHAR) AS data_type, CAST(column_type AS CHAR) AS column_type, CAST(is_nullable AS CHAR) AS is_nullable, CAST(column_default AS CHAR) AS column_default, CAST(column_key AS CHAR) AS column_key, CAST(extra AS CHAR) AS extra, CAST(column_comment AS CHAR) AS column_comment, CAST(collation_name AS CHAR) AS collation_name FROM information_schema.columns WHERE table_schema = ? AND table_name = ? ORDER BY ordinal_position"
const foreignKeysSQL = "SELECT CAST(kcu.constraint_name AS CHAR) AS constraint_name, CAST(kcu.column_name AS CHAR) AS column_name, CAST(kcu.referenced_table_schema AS CHAR) AS referenced_table_schema, CAST(kcu.referenced_table_name AS CHAR) AS referenced_table_name, CAST(kcu.referenced_column_name AS CHAR) AS referenced_column_name FROM information_schema.key_column_usage kcu WHERE kcu.table_schema = ? AND kcu.table_name = ? AND kcu.referenced_table_name IS NOT NULL ORDER BY kcu.constraint_name, kcu.ordinal_position"

func qualified(db, name string) string {
	return "`" + strings.ReplaceAll(db, "`", "``") + "`.`" + strings.ReplaceAll(name, "`", "``") + "`"
}
func (c *catalog) objectDetail(ctx context.Context, cfg model.Config, path model.NodePath, approx bool) (model.ObjectDetail, error) {
	if path.Get("procedure") != nil || path.Get("function") != nil {
		return c.routineDetail(ctx, cfg, path)
	}
	if path.Get("trigger") != nil {
		return c.triggerDetail(ctx, cfg, path)
	}
	db := path.Get("db")
	if db == nil {
		return model.ObjectDetail{}, invalid("object_detail: path has no database segment")
	}
	table := path.Get("table")
	view := path.Get("view") != nil
	if table == nil {
		table = path.Get("view")
	}
	if table == nil {
		return model.ObjectDetail{}, invalid("object_detail: path has no table/view segment")
	}
	var cols catalogData
	var colErr, idxErr, fkErr error
	indexes := []model.IndexDef{}
	fks := []model.ForeignKey{}
	var ddl *string
	var est *int64
	var wg sync.WaitGroup
	wg.Go(func() { cols, colErr = c.query(ctx, cfg, columnDetailSQL, *db, *table) })
	if !view {
		wg.Go(func() { indexes, idxErr = c.indexes(ctx, cfg, *db, *table) })
		wg.Go(func() { fks, fkErr = c.foreignKeys(ctx, cfg, *db, *table) })
		if approx {
			wg.Go(func() {
				data, e := c.query(ctx, cfg, "SELECT CAST(table_rows AS SIGNED) FROM information_schema.tables WHERE table_schema = ? AND table_name = ? AND table_type = 'BASE TABLE'", *db, *table)
				if e == nil && len(data.Rows) > 0 {
					if n, err := strconv.ParseInt(text(data.Rows[0][0]), 10, 64); err == nil && n >= 0 {
						est = &n
					}
				}
			})
		}
	}
	wg.Go(func() {
		kw := "TABLE"
		if view {
			kw = "VIEW"
		}
		data, e := c.query(ctx, cfg, "SHOW CREATE "+kw+" "+qualified(*db, *table))
		if e == nil && len(data.Rows) > 0 && len(data.Rows[0]) > 1 {
			ddl = stringPtr(data.Rows[0][1])
		}
	})
	wg.Wait()
	for _, e := range []error{colErr, idxErr, fkErr} {
		if e != nil {
			return model.ObjectDetail{}, e
		}
	}
	kind := model.NodeTable
	if view {
		kind = model.NodeView
	}
	d := model.NewObjectDetail(*table, kind)
	d.Indexes = indexes
	d.ForeignKeys = fks
	d.DDL = ddl
	d.RowCount = est
	for _, r := range cols.Rows {
		if len(r) < 9 {
			return model.ObjectDetail{}, upstream(errors.New("column detail result has missing fields"))
		}
		if text(r[5]) == "PRI" {
			d.PrimaryKey = append(d.PrimaryKey, text(r[0]))
		}
		typ := text(r[2])
		if typ == "" {
			typ = text(r[1])
		}
		d.Columns = append(d.Columns, model.ColumnDef{Name: text(r[0]), DataType: typ, Nullable: strings.EqualFold(text(r[3]), "YES"), Default: stringPtr(r[4]), Key: nonemptyPtr(r[5]), Extra: nonemptyPtr(r[6]), Comment: nonemptyPtr(r[7]), Collation: nonemptyPtr(r[8])})
	}
	return d, nil
}
func (c *catalog) indexes(ctx context.Context, cfg model.Config, db, table string) ([]model.IndexDef, error) {
	data, e := c.query(ctx, cfg, "SHOW INDEX FROM "+qualified(db, table))
	if e != nil {
		return []model.IndexDef{}, nil
	}
	names := map[string]int{}
	for i, n := range data.Names {
		names[n] = i
	}
	get := func(r []any, name string) any {
		if i, ok := names[name]; ok && i < len(r) {
			return r[i]
		}
		return nil
	}
	type column struct {
		seq  int64
		name string
	}
	type group struct {
		idx  model.IndexDef
		cols []column
	}
	var order []string
	by := map[string]*group{}
	for _, r := range data.Rows {
		name := text(get(r, "Key_name"))
		g := by[name]
		if g == nil {
			unique := false
			if v := get(r, "Non_unique"); v != nil {
				unique = number(v) == 0
			}
			g = &group{idx: model.IndexDef{Name: name, Columns: []string{}, Unique: unique, Method: stringPtr(get(r, "Index_type"))}}
			by[name] = g
			order = append(order, name)
		}
		g.cols = append(g.cols, column{number(get(r, "Seq_in_index")), text(get(r, "Column_name"))})
	}
	out := []model.IndexDef{}
	for _, n := range order {
		g := by[n]
		sort.SliceStable(g.cols, func(i, j int) bool { return g.cols[i].seq < g.cols[j].seq })
		for _, col := range g.cols {
			g.idx.Columns = append(g.idx.Columns, col.name)
		}
		out = append(out, g.idx)
	}
	return out, nil
}
func (c *catalog) foreignKeys(ctx context.Context, cfg model.Config, db, table string) ([]model.ForeignKey, error) {
	data, e := c.query(ctx, cfg, foreignKeysSQL, db, table)
	if e != nil {
		return nil, e
	}
	var order []string
	by := map[string]*model.ForeignKey{}
	for _, r := range data.Rows {
		if len(r) < 5 {
			return nil, upstream(errors.New("foreign key result has missing fields"))
		}
		name := text(r[0])
		g := by[name]
		if g == nil {
			g = &model.ForeignKey{Name: name, Columns: []string{}, RefTable: text(r[3]), RefColumns: []string{}, RefSchema: stringPtr(r[2])}
			by[name] = g
			order = append(order, name)
		}
		g.Columns = append(g.Columns, text(r[1]))
		if r[4] != nil {
			g.RefColumns = append(g.RefColumns, text(r[4]))
		}
	}
	out := []model.ForeignKey{}
	for _, n := range order {
		out = append(out, *by[n])
	}
	return out, nil
}
func (c *catalog) routineDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	db := path.Get("db")
	if db == nil {
		return model.ObjectDetail{}, invalid("routine_detail: path has no database segment")
	}
	name := path.Get("function")
	kind := model.NodeFunction
	kw := "FUNCTION"
	if name == nil {
		name = path.Get("procedure")
		kind = model.NodeProcedure
		kw = "PROCEDURE"
	}
	if name == nil {
		return model.ObjectDetail{}, invalid("routine_detail: path has no routine segment")
	}
	run, cancel := cfg.Context(ctx)
	defer cancel()
	lease, e := c.p.lease(run, cfg)
	if e != nil {
		return model.ObjectDetail{}, e
	}
	defer lease.Close()
	d := model.NewObjectDetail(*name, kind)
	data, e := queryCatalog(run, lease, "SELECT CAST(ordinal_position AS SIGNED) AS ordinal_position, CAST(parameter_mode AS CHAR) AS parameter_mode, CAST(parameter_name AS CHAR) AS parameter_name, CAST(dtd_identifier AS CHAR) AS dtd_identifier FROM information_schema.parameters WHERE specific_schema = ? AND specific_name = ? ORDER BY ordinal_position", *db, *name)
	if e == nil {
		for _, r := range data.Rows {
			if len(r) < 4 {
				continue
			}
			n := text(r[2])
			extra := nonemptyPtr(r[1])
			if number(r[0]) == 0 {
				n = "(return)"
				v := "RETURNS"
				extra = &v
			}
			d.Columns = append(d.Columns, model.ColumnDef{Name: n, DataType: text(r[3]), Nullable: true, Extra: extra})
		}
	}
	if data, e = queryCatalog(run, lease, "SHOW CREATE "+kw+" "+qualified(*db, *name)); e == nil && len(data.Rows) > 0 && len(data.Rows[0]) > 2 {
		d.DDL = stringPtr(data.Rows[0][2])
	}
	return d, nil
}
func (c *catalog) triggerDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	db := path.Get("db")
	if db == nil {
		return model.ObjectDetail{}, invalid("trigger_detail: path has no database segment")
	}
	name := path.Get("trigger")
	if name == nil {
		return model.ObjectDetail{}, invalid("trigger_detail: path has no trigger segment")
	}
	d := model.NewObjectDetail(*name, model.NodeTrigger)
	data, e := c.query(ctx, cfg, "SELECT CAST(event_manipulation AS CHAR) AS event_manipulation, CAST(action_timing AS CHAR) AS action_timing, CAST(event_object_table AS CHAR) AS event_object_table FROM information_schema.triggers WHERE trigger_schema = ? AND trigger_name = ?", *db, *name)
	if e != nil {
		return d, e
	}
	if len(data.Rows) > 0 && len(data.Rows[0]) >= 3 {
		r := data.Rows[0]
		d.Extra = map[string]any{"timing": r[1], "event": r[0], "table": r[2]}
	}
	// SHOW CREATE TRIGGER is unqualified in source and requires its own held
	// session with USE first; release only after reading that same connection.
	run, cancel := cfg.Context(ctx)
	defer cancel()
	lease, e := c.p.lease(run, cfg)
	if e != nil {
		return d, nil
	}
	defer lease.Close()
	conn, e := acquireConn(run, lease, 10*time.Second)
	if e != nil {
		return d, nil
	}
	defer conn.Close()
	if _, e = conn.ExecContext(run, useDBSQL(*db)); e != nil {
		return d, nil
	}
	rows, e := conn.QueryContext(run, "SHOW CREATE TRIGGER `"+strings.ReplaceAll(*name, "`", "``")+"`")
	if e != nil {
		return d, nil
	}
	defer rows.Close()
	names, e := rows.Columns()
	if e != nil || len(names) < 3 {
		return d, nil
	}
	if rows.Next() {
		vals := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if rows.Scan(ptrs...) == nil {
			d.DDL = stringPtr(vals[2])
		}
	}
	return d, nil
}
