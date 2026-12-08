package mysql

import (
	"context"
	"fmt"
	"otto/internal/dbdrivers/model"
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
	conn, e := acquireConn(run, lease, 10*time.Second)
	if e != nil {
		return catalogData{}, e
	}
	defer conn.Close()
	rows, e := conn.QueryContext(run, q, args...)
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
func (c *catalog) schemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	data, e := c.query(ctx, cfg, "SELECT CAST(schema_name AS CHAR) FROM information_schema.schemata ORDER BY schema_name IN ('mysql','information_schema','performance_schema','sys'), schema_name")
	if e != nil {
		return nil, e
	}
	out := []model.SchemaNode{}
	for _, r := range data.Rows {
		name := text(r[0])
		out = append(out, model.NewSchemaNode("db:"+name, name, model.NodeDatabase).Expandable())
	}
	return out, nil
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
	// Source best effort: missing routine/trigger visibility never hides tables.
	if data, e := c.query(ctx, cfg, "SELECT CAST(routine_type AS CHAR), COUNT(*) FROM information_schema.routines WHERE routine_schema = ? GROUP BY routine_type", *db); e == nil {
		for _, f := range []struct{ typ, id, label string }{{"PROCEDURE", "procedures", "Procedures"}, {"FUNCTION", "functions", "Functions"}} {
			for _, r := range data.Rows {
				if strings.EqualFold(text(r[0]), f.typ) && number(r[1]) > 0 {
					out = append(out, model.NewSchemaNode(parent.Child("folder", f.id).ID(), f.label, model.NodeFolder).WithDetail(strconv.FormatInt(number(r[1]), 10)).Expandable())
				}
			}
		}
	}
	if data, e := c.query(ctx, cfg, "SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema = ?", *db); e == nil && len(data.Rows) > 0 && number(data.Rows[0][0]) > 0 {
		out = append(out, model.NewSchemaNode(parent.Child("folder", "triggers").ID(), "Triggers", model.NodeFolder).WithDetail(strconv.FormatInt(number(data.Rows[0][0]), 10)).Expandable())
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
		q = "SELECT CAST(table_name AS CHAR) FROM information_schema.tables WHERE table_schema = ? AND table_type = ?"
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
	est := map[string]int64{}
	if counts && expand {
		d, e := c.query(ctx, cfg, "SELECT CAST(table_name AS CHAR), CAST(table_rows AS SIGNED) FROM information_schema.tables WHERE table_schema = ? AND table_type = ?", db, typ)
		if e == nil {
			for _, r := range d.Rows {
				est[text(r[0])] = number(r[1])
			}
		}
	}
	parent := model.ParseNodePath("db:" + db)
	out := []model.SchemaNode{}
	for _, r := range data.Rows {
		name := text(r[0])
		n := model.NewSchemaNode(parent.Child(seg, name).ID(), name, kind)
		if expand {
			n = n.Expandable()
		}
		if v, ok := est[name]; ok {
			n = n.WithDetail(model.CompactCount(v))
		}
		out = append(out, n)
	}
	return out, nil
}

func (c *catalog) schemaNodeCounts(ctx context.Context, cfg model.Config, parent model.NodePath, labels []string) ([]model.SchemaCountEntry, error) {
	if len(labels) == 0 {
		return []model.SchemaCountEntry{}, nil
	}
	db := parent.Get("db")
	folder := parent.Get("folder")
	if db == nil || folder == nil || (*folder != "tables" && *folder != "views") {
		return []model.SchemaCountEntry{}, nil
	}
	typ := "BASE TABLE"
	if *folder == "views" {
		typ = "VIEW"
	}
	limit := min(len(labels), 64)
	names := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for _, label := range labels {
		if len(names) >= 64 {
			break
		}
		if label == "" {
			continue
		}
		if _, dup := seen[label]; dup {
			continue
		}
		seen[label] = struct{}{}
		names = append(names, label)
	}
	if len(names) == 0 {
		return []model.SchemaCountEntry{}, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")
	q := "SELECT CAST(table_name AS CHAR), CAST(COALESCE(table_rows, 0) AS SIGNED) FROM information_schema.tables WHERE table_schema = ? AND table_type = ? AND table_name IN (" + placeholders + ")"
	args := make([]any, 0, 2+len(names))
	args = append(args, *db, typ)
	for _, name := range names {
		args = append(args, name)
	}
	data, e := c.query(ctx, cfg, q, args...)
	if e != nil {
		return nil, e
	}
	counts := make(map[string]int64, len(data.Rows))
	for _, r := range data.Rows {
		counts[text(r[0])] = number(r[1])
	}
	out := make([]model.SchemaCountEntry, 0, len(counts))
	for _, name := range names {
		if est, ok := counts[name]; ok {
			out = append(out, model.SchemaCountEntry{Label: name, Detail: model.CompactCount(est)})
		}
	}
	return out, nil
}
