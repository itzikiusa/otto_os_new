package mysql

import (
	"context"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strconv"
	"strings"
)

func (c *catalog) nativeGrants(ctx context.Context, cfg model.Config) ([]model.NativeGrant, error) {
	data, e := c.query(ctx, cfg, "SHOW GRANTS")
	if e != nil {
		return nil, e
	}
	rows := []string{}
	for _, r := range data.Rows {
		if len(r) == 0 {
			return nil, nativeScopeError("native privilege inspection returned no grants")
		}
		rows = append(rows, text(r[0]))
	}
	grants, e := parseNativeGrants(rows)
	if e != nil {
		return nil, e
	}
	for _, g := range grants {
		if g.Operation == "db_query" {
			found := false
			for _, row := range rows {
				found = found || strings.Contains(row, "SHOW VIEW") && strings.Contains(row, " ON `"+g.Child+"`.* TO ")
			}
			if !found {
				return nil, nativeScopeError("query credentials need SHOW VIEW so definer-view privileges can be inspected")
			}
		}
	}
	data, e = c.query(ctx, cfg, "SELECT COUNT(*) FROM information_schema.views WHERE security_type <> 'INVOKER'")
	if e != nil {
		return nil, e
	}
	if len(data.Rows) == 0 || len(data.Rows[0]) == 0 {
		return nil, upstream(errors.New("native privilege inspection returned no count"))
	}
	count, err := privilegeCount(data.Rows[0][0])
	if err != nil {
		return nil, err
	}
	if count != 0 {
		return nil, nativeScopeError("definer views require a separately verified adapter")
	}
	writes := false
	for _, g := range grants {
		if g.Operation != "db_data" {
			continue
		}
		writes = true
		visible := false
		for _, row := range rows {
			visible = visible || strings.Contains(row, "TRIGGER") && strings.Contains(row, " ON `"+g.Child+"`.* TO ")
		}
		if !visible {
			return nil, nativeScopeError("data-write credentials need inspectable trigger privileges")
		}
		data, e = c.query(ctx, cfg, "SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema = ?", g.Child)
		if e != nil {
			return nil, e
		}
		if len(data.Rows) == 0 || len(data.Rows[0]) == 0 {
			return nil, upstream(errors.New("native privilege inspection returned no count"))
		}
		count, err := privilegeCount(data.Rows[0][0])
		if err != nil {
			return nil, err
		}
		if count != 0 {
			return nil, nativeScopeError("native triggers may cross the permitted database scope")
		}
	}
	if writes {
		grants = append(grants, model.NativeGrant{Child: "", Operation: "db_data"})
	}
	return grants, nil
}

func privilegeCount(value any) (int64, error) {
	if value == nil {
		return 0, upstream(errors.New("native privilege inspection returned a NULL count"))
	}
	n, e := strconv.ParseInt(text(value), 10, 64)
	if e != nil {
		return 0, upstream(errors.New("native privilege inspection returned an invalid count"))
	}
	return n, nil
}
