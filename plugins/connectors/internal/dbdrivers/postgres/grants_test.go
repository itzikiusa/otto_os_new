package postgres

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestNativeCredentialCeilingRefusesElevatedAndInheritedAuthority(t *testing.T) {
	for _, blocked := range []string{"role", "membership", "database", "routine", "view", "trigger", "cascade"} {
		t.Run(blocked, func(t *testing.T) {
			f := newWireFixture(t, nativeGrantFixture(blocked))
			driver := newFixtureDriver(t)
			ctx := fixtureContext(t)
			cfg := f.config()
			defer driver.Close(ctx, cfg.CacheKey())
			_, err := driver.NativeGrants(ctx, cfg)
			if err == nil || !strings.Contains(err.Error(), "native_scope_required") || !strings.Contains(err.Error(), "administrator-provisioned restricted credential") {
				t.Fatalf("%s authority accepted or wrong refusal: %v", blocked, err)
			}
		})
	}
}

func TestNativeCredentialCeilingReportsOnlyActualScopedOperations(t *testing.T) {
	f := newWireFixture(t, nativeGrantFixture(""))
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	grants, err := driver.NativeGrants(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.NativeGrant{{Child: "shop", Operation: "db_browse"}, {Child: "shop", Operation: "db_query"}, {Child: "shop", Operation: "db_data"}, {Child: "shop", Operation: "db_data"}, {Child: "schema_only", Operation: "db_schema"}}
	if !reflect.DeepEqual(grants, want) {
		t.Fatalf("actual credential ceiling changed: got %+v want %+v", grants, want)
	}
}

func nativeGrantFixture(blocked string) func(wireRequest) wireResult {
	return func(req wireRequest) wireResult {
		flag := func(name string) wireResult {
			return fixtureRows([]string{"allowed"}, []uint32{pgtype.BoolOID}, []any{blocked == name})
		}
		count := func(name string) wireResult {
			n := int64(0)
			if blocked == name {
				n = 1
			}
			return fixtureRows([]string{"count"}, []uint32{pgtype.Int8OID}, []any{n})
		}
		sql := req.SQL
		switch {
		case strings.Contains(sql, "rolsuper OR"):
			return flag("role")
		case strings.Contains(sql, "pg_auth_members"):
			return count("membership")
		case strings.Contains(sql, "has_database_privilege"):
			return flag("database")
		case strings.Contains(sql, "count(*) FROM pg_proc"):
			return count("routine")
		case strings.Contains(sql, "count(*) FROM pg_class"):
			return count("view")
		case strings.Contains(sql, "count(*) FROM pg_trigger"):
			return count("trigger")
		case strings.Contains(sql, "count(*) FROM pg_constraint"):
			return count("cascade")
		case strings.Contains(sql, "SELECT nspname, has_schema_privilege"):
			return fixtureRows([]string{"nspname", "create", "usage"}, []uint32{pgtype.TextOID, pgtype.BoolOID, pgtype.BoolOID}, []any{"shop", false, true}, []any{"schema_only", true, false})
		case strings.Contains(sql, "COALESCE(bool_or"):
			return fixtureRows([]string{"read", "write", "owner"}, []uint32{pgtype.BoolOID, pgtype.BoolOID, pgtype.BoolOID}, []any{true, true, false})
		case strings.Contains(sql, "has_sequence_privilege"):
			return fixtureRows([]string{"exists"}, []uint32{pgtype.BoolOID}, []any{true})
		default:
			return unsupportedFixture(req)
		}
	}
}
