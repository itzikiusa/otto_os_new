package mysql

import (
	"context"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strconv"
	"strings"
	"time"
)

type catalog struct{ p *poolManager }

func newCatalog(p *poolManager) *catalog { return &catalog{p: p} }

type catalogData struct {
	Names []string
	Rows  [][]any
}

func text(v any) string {
	if v == nil {
		return ""
	}
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return fmt.Sprint(v)
}
func number(v any) int64 { n, _ := strconv.ParseInt(text(v), 10, 64); return n }
func stringPtr(v any) *string {
	if v == nil {
		return nil
	}
	s := text(v)
	return &s
}
func nonemptyPtr(v any) *string {
	s := stringPtr(v)
	if s != nil && *s == "" {
		return nil
	}
	return s
}
func (c *catalog) query(ctx context.Context, cfg model.Config, q string, args ...any) (catalogData, error) {
	run, cancel := cfg.Context(ctx)
	defer cancel()
	lease, e := c.p.lease(run, cfg)
	if e != nil {
		return catalogData{}, e
	}
	defer lease.Close()
	return queryCatalog(run, lease, q, args...)
}

func queryCatalog(ctx context.Context, lease *poolLease, q string, args ...any) (catalogData, error) {
	conn, e := acquireConn(ctx, lease, 10*time.Second)
	if e != nil {
		return catalogData{}, e
	}
	defer conn.Close()
	rows, e := conn.QueryContext(ctx, q, args...)
	if e != nil {
		return catalogData{}, upstream(e)
	}
	defer rows.Close()
	names, e := rows.Columns()
	if e != nil {
		return catalogData{}, upstream(e)
	}
	out := catalogData{Names: names, Rows: [][]any{}}
	for rows.Next() {
		v := make([]any, len(names))
		ptrs := make([]any, len(v))
		for i := range v {
			ptrs[i] = &v[i]
		}
		if e = rows.Scan(ptrs...); e != nil {
			return catalogData{}, upstream(e)
		}
		for i, x := range v {
			if b, ok := x.([]byte); ok {
				v[i] = string(b)
			}
		}
		out.Rows = append(out.Rows, v)
	}
	if e = rows.Err(); e != nil {
		return catalogData{}, upstream(e)
	}
	return out, nil
}
func (c *catalog) schemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, *string, error) {
	data, e := c.query(ctx, cfg, "SELECT CAST(schema_name AS CHAR), CAST(VERSION() AS CHAR) FROM information_schema.schemata ORDER BY schema_name IN ('mysql','information_schema','performance_schema','sys'), schema_name")
	if e != nil {
		return nil, nil, e
	}
	nodes := make([]model.SchemaNode, 0, len(data.Rows))
	for _, r := range data.Rows {
		name := text(r[0])
		nodes = append(nodes, model.NewSchemaNode("db:"+name, name, model.NodeDatabase).Expandable())
	}
	var version *string
	if len(data.Rows) > 0 {
		if value := strings.TrimSpace(text(data.Rows[0][1])); value != "" {
			version = &value
		}
	}
	return nodes, version, nil
}
func (c *catalog) schemaChildren(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string, counts bool) ([]model.SchemaNode, error) {
	db := parent.Get("db")
	if db == nil {
		return nil, invalid("schema_children: parent has no database segment")
	}
	if table := parent.Get("table"); table != nil {
		q := "SELECT CAST(column_name AS CHAR), CAST(column_type AS CHAR) FROM information_schema.columns WHERE table_schema = ? AND table_name = ?"
		args := []any{*db, *table}
		if filter != nil && *filter != "" {
			q += " AND LOWER(CAST(column_name AS CHAR)) LIKE LOWER(?)"
			args = append(args, "%"+*filter+"%")
		}
		q += " ORDER BY ordinal_position"
		data, e := c.query(ctx, cfg, q, args...)
		if e != nil {
			return nil, e
		}
		out := []model.SchemaNode{}
		for _, r := range data.Rows {
			name := text(r[0])
			out = append(out, model.NewSchemaNode(parent.Child("column", name).ID(), name, model.NodeColumn).WithDetail(text(r[1])))
		}
		return out, nil
	}
	if folder := parent.Get("folder"); folder != nil {
		return c.objects(ctx, cfg, *db, *folder, filter, counts)
	}
	out := []model.SchemaNode{model.NewSchemaNode(parent.Child("folder", "tables").ID(), "Tables", model.NodeFolder).Expandable(), model.NewSchemaNode(parent.Child("folder", "views").ID(), "Views", model.NodeFolder).Expandable()}
	// A failed combined privilege-sensitive lookup leaves the two base folders.
	const folderCountsSQL = "SELECT CAST(routine_type AS CHAR) AS kind, COUNT(*) AS cnt FROM information_schema.routines WHERE routine_schema = ? GROUP BY routine_type UNION ALL SELECT 'TRIGGER' AS kind, COUNT(*) AS cnt FROM information_schema.triggers WHERE trigger_schema = ?"
	data, e := c.query(ctx, cfg, folderCountsSQL, *db, *db)
	if e != nil {
		return out, nil
	}
	for _, f := range []struct{ typ, id, label string }{
		{"PROCEDURE", "procedures", "Procedures"},
		{"FUNCTION", "functions", "Functions"},
		{"TRIGGER", "triggers", "Triggers"},
	} {
		for _, row := range data.Rows {
			if strings.EqualFold(text(row[0]), f.typ) && number(row[1]) > 0 {
				out = append(out, model.NewSchemaNode(parent.Child("folder", f.id).ID(), f.label, model.NodeFolder).
					WithDetail(strconv.FormatInt(number(row[1]), 10)).Expandable())
				break
			}
		}
	}
	return out, nil
}
func (c *catalog) objects(ctx context.Context, cfg model.Config, db, folder string, filter *string, counts bool) ([]model.SchemaNode, error) {
	var q, nameCol, seg, typ string
	var kind model.NodeKind
	expand := false
	switch folder {
	case "tables", "views":
		typ = "BASE TABLE"
		kind = model.NodeTable
		seg = "table"
		if folder == "views" {
			typ = "VIEW"
			kind = model.NodeView
			seg = "view"
		}
		q = "SELECT CAST(table_name AS CHAR)"
		if counts {
			q += ", CAST(table_rows AS SIGNED)"
		}
		q += " FROM information_schema.tables WHERE table_schema = ? AND table_type = ?"
		nameCol = "table_name"
		expand = true
	case "procedures", "functions":
		typ = "PROCEDURE"
		kind = model.NodeProcedure
		seg = "procedure"
		if folder == "functions" {
			typ = "FUNCTION"
			kind = model.NodeFunction
			seg = "function"
		}
		q = "SELECT CAST(routine_name AS CHAR) FROM information_schema.routines WHERE routine_schema = ? AND routine_type = ?"
		nameCol = "routine_name"
	case "triggers":
		q = "SELECT CAST(trigger_name AS CHAR) FROM information_schema.triggers WHERE trigger_schema = ?"
		nameCol = "trigger_name"
		kind = model.NodeTrigger
		seg = "trigger"
	default:
		return nil, invalid("unknown folder: " + folder)
	}
	args := []any{db}
	if folder != "triggers" {
		args = append(args, typ)
	}
	if filter != nil && *filter != "" {
		q += " AND LOWER(CAST(" + nameCol + " AS CHAR)) LIKE LOWER(?)"
		args = append(args, "%"+*filter+"%")
	}
	q += " ORDER BY " + nameCol
	data, e := c.query(ctx, cfg, q, args...)
	if e != nil {
		return nil, e
	}
	parent := model.ParseNodePath("db:" + db)
	out := []model.SchemaNode{}
	for _, r := range data.Rows {
		name := text(r[0])
		n := model.NewSchemaNode(parent.Child(seg, name).ID(), name, kind)
		if expand {
			n = n.Expandable()
			if counts {
				n = n.WithDetail(model.CompactCount(number(r[1])))
			}
		}
		out = append(out, n)
	}
	return out, nil
}
