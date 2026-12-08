package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"otto/internal/dbdrivers/model"
)

func (d *Driver) SchemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	out := []model.SchemaNode{}
	err := d.query(ctx, cfg, sqlSchemaRoot, nil, func(row pgx.Rows) error {
		var name string
		if err := row.Scan(&name); err != nil {
			return err
		}
		out = append(out, model.NewSchemaNode("db:"+name, name, model.NodeSchema).Expandable())
		return nil
	})
	return out, err
}

func (d *Driver) SchemaChildren(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string) ([]model.SchemaNode, error) {
	schema := parent.Get("db")
	if schema == nil {
		return nil, invalid("schema_children: parent has no schema segment")
	}
	for _, kind := range []string{"table", "view", "matview"} {
		if object := parent.Get(kind); object != nil {
			return d.columns(ctx, cfg, *schema, *object, parent, filter)
		}
	}
	if folder := parent.Get("folder"); folder != nil {
		return d.folder(ctx, cfg, *schema, *folder, filter)
	}
	out := []model.SchemaNode{model.NewSchemaNode(parent.Child("folder", "tables").ID(), "Tables", model.NodeFolder).Expandable(), model.NewSchemaNode(parent.Child("folder", "views").ID(), "Views", model.NodeFolder).Expandable()}
	for _, item := range []struct{ sql, folder, label string }{{sqlMatviewCount, "matviews", "Materialized Views"}, {sqlFunctionCount, "functions", "Functions"}} {
		var count int64
		err := d.query(ctx, cfg, item.sql, []any{*schema}, func(row pgx.Rows) error { return row.Scan(&count) })
		if err == nil && count > 0 {
			out = append(out, model.NewSchemaNode(parent.Child("folder", item.folder).ID(), item.label, model.NodeFolder).WithDetail(fmt.Sprint(count)).Expandable())
		}
	}
	return out, nil
}

func (d *Driver) SchemaChildrenWithCounts(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string, _ bool) ([]model.SchemaNode, error) {
	return d.SchemaChildren(ctx, cfg, parent, filter)
}

func (d *Driver) columns(ctx context.Context, cfg model.Config, schema, table string, parent model.NodePath, filter *string) ([]model.SchemaNode, error) {
	sql, args := sqlColumns, []any{schema, table}
	if filter != nil && *filter != "" {
		sql = sqlColumnsFiltered
		args = append(args, "%"+*filter+"%")
	}
	out := []model.SchemaNode{}
	err := d.query(ctx, cfg, sql, args, func(row pgx.Rows) error {
		var name, kind string
		if err := row.Scan(&name, &kind); err != nil {
			return err
		}
		out = append(out, model.NewSchemaNode(parent.Child("column", name).ID(), name, model.NodeColumn).WithDetail(kind))
		return nil
	})
	return out, err
}

func (d *Driver) folder(ctx context.Context, cfg model.Config, schema, folder string, filter *string) ([]model.SchemaNode, error) {
	base := model.ParseNodePath("db:" + schema)
	kind, segment := model.NodeTable, "table"
	sql := ""
	args := []any{schema}
	if folder == "functions" {
		kind, segment = model.NodeFunction, "function"
		sql = sqlFunctions
		if filter != nil && *filter != "" {
			sql = sqlFunctionsFiltered
			args = append(args, "%"+*filter+"%")
		}
	} else {
		relkinds := ""
		switch folder {
		case "tables":
			relkinds = "'r','p'"
		case "views":
			relkinds = "'v'"
			kind, segment = model.NodeView, "view"
		case "matviews":
			relkinds = "'m'"
			kind, segment = model.NodeView, "matview"
		default:
			return nil, invalid("unknown folder: " + folder)
		}
		sql = strings.ReplaceAll(sqlFolderBase, "{in_list}", relkinds)
		if filter != nil && *filter != "" {
			sql += " AND c.relname ILIKE $2"
			args = append(args, "%"+*filter+"%")
		}
		sql += " ORDER BY c.relname"
	}
	out := []model.SchemaNode{}
	err := d.query(ctx, cfg, sql, args, func(row pgx.Rows) error {
		var name string
		if err := row.Scan(&name); err != nil {
			return err
		}
		node := model.NewSchemaNode(base.Child(segment, name).ID(), name, kind)
		if folder != "functions" {
			node = node.Expandable()
		}
		out = append(out, node)
		return nil
	})
	return out, err
}

// SchemaNodeCounts pushes requested-label row estimates down to a single
// indexed pg_class lookup (capped at 64 labels), avoiding full schema scans.
func (d *Driver) SchemaNodeCounts(ctx context.Context, cfg model.Config, parent model.NodePath, labels []string) ([]model.SchemaCountEntry, error) {
	if len(labels) == 0 {
		return []model.SchemaCountEntry{}, nil
	}
	schema := parent.Get("db")
	folder := parent.Get("folder")
	if schema == nil || folder == nil || (*folder != "tables" && *folder != "matviews") {
		return []model.SchemaCountEntry{}, nil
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
	const q = `SELECT c.relname, GREATEST(c.reltuples, 0)::bigint FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = ANY($2) AND c.relkind IN ('r','p','m')`
	counts := make(map[string]int64, len(names))
	err := d.query(ctx, cfg, q, []any{*schema, names}, func(row pgx.Rows) error {
		var name string
		var est int64
		if err := row.Scan(&name, &est); err != nil {
			return err
		}
		counts[name] = est
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]model.SchemaCountEntry, 0, len(counts))
	for _, name := range names {
		if est, ok := counts[name]; ok {
			out = append(out, model.SchemaCountEntry{Label: name, Detail: model.CompactCount(est)})
		}
	}
	return out, nil
}
