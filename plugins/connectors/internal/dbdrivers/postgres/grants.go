package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func nativeScopeRequired(reason string) error {
	return core.Error{Kind: core.Forbidden, Detail: "native_scope_required: " + reason + "; configure an administrator-provisioned restricted credential profile"}
}

func (d *Driver) NativeGrants(ctx context.Context, cfg model.Config) ([]model.NativeGrant, error) {
	var elevated, database bool
	var memberships int64
	if err := d.scalar(ctx, cfg, sqlNativeElevated, nil, &elevated); err != nil {
		return nil, err
	}
	if err := d.scalar(ctx, cfg, sqlNativeMemberships, nil, &memberships); err != nil {
		return nil, err
	}
	if err := d.scalar(ctx, cfg, sqlNativeDatabaseAuthority, nil, &database); err != nil {
		return nil, err
	}
	if elevated || memberships != 0 || database {
		return nil, nativeScopeRequired("native role has administrative, inherited-role, database-owner, CREATE, or TEMP authority")
	}
	unsafe := false
	for _, sql := range []string{sqlNativeUnsafeRoutines, sqlNativeUnsafeObjects, sqlNativeTriggers, sqlNativeCascades} {
		var count int64
		if err := d.scalar(ctx, cfg, sql, nil, &count); err != nil {
			return nil, err
		}
		unsafe = unsafe || count != 0
	}
	if unsafe {
		return nil, nativeScopeRequired("native routine, view, foreign-table, or trigger authority cannot prove the requested scope")
	}
	type schemaRights struct {
		name          string
		create, usage bool
	}
	schemas := []schemaRights{}
	if err := d.query(ctx, cfg, sqlNativeSchemas, nil, func(row pgx.Rows) error {
		var s schemaRights
		if err := row.Scan(&s.name, &s.create, &s.usage); err != nil {
			return err
		}
		schemas = append(schemas, s)
		return nil
	}); err != nil {
		return nil, err
	}
	out := []model.NativeGrant{}
	for _, schema := range schemas {
		if schema.usage {
			out = append(out, model.NativeGrant{Child: schema.name, Operation: "db_browse"})
		}
		if schema.create {
			out = append(out, model.NativeGrant{Child: schema.name, Operation: "db_schema"})
		}
		if !schema.usage {
			continue
		}
		var read, write, owner bool
		if err := d.scalar(ctx, cfg, sqlNativeRights, []any{schema.name}, &read, &write, &owner); err != nil {
			return nil, err
		}
		for _, operation := range []struct {
			allowed   bool
			operation string
		}{{read, "db_query"}, {write, "db_data"}, {owner, "db_schema"}} {
			if operation.allowed {
				out = append(out, model.NativeGrant{Child: schema.name, Operation: operation.operation})
			}
		}
		var sequences bool
		if err := d.scalar(ctx, cfg, sqlNativeSequences, []any{schema.name}, &sequences); err != nil {
			return nil, err
		}
		if sequences {
			out = append(out, model.NativeGrant{Child: schema.name, Operation: "db_data"})
		}
	}
	return out, nil
}
