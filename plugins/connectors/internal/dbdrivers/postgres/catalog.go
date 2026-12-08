package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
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
