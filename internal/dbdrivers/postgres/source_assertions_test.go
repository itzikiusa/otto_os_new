package postgres

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/sqlutil"
)

func TestSourceReadRoutingQuoteAndRawBudgetAssertions(t *testing.T) {
	for _, sql := range []string{"SELECT 1", "  select * from t", "WITH c AS (SELECT 1) SELECT * FROM c", "EXPLAIN SELECT 1", "TABLE customers", "VALUES (1),(2)", "-- c\nSELECT 1"} {
		if !returnsRows(sql) {
			t.Fatal(sql)
		}
	}
	for _, sql := range []string{"INSERT INTO t VALUES (1)", "UPDATE t SET a = 1", "DELETE FROM t", "CREATE TABLE t (id INT)", "DROP TABLE t", "TRUNCATE t"} {
		if returnsRows(sql) {
			t.Fatal(sql)
		}
	}
	if quoteIdent("plain") != `"plain"` || quoteIdent(`we"ird`) != `"we""ird"` || searchPathSQL(ptr("public")) != `SET search_path TO "public"` {
		t.Fatal("source identifier escaping")
	}
	for _, test := range []struct {
		raw  []byte
		oid  uint32
		size uint64
	}{{nil, pgtype.TextOID, 4}, {[]byte(strings.Repeat("x", 100)), pgtype.TextOID, 100}, {[]byte{1, 2, 3}, 99999, 4}, {make([]byte, 8), pgtype.Int8OID, 24}, {make([]byte, 4*1048576), pgtype.JSONOID, 1048576}} {
		if got := rowJSONSize([][]byte{test.raw}, []pgconn.FieldDescription{{DataTypeOID: test.oid}}); got != test.size+5 {
			t.Fatalf("row estimate %d want%d", got, test.size+5)
		}
	}
}

func TestSourceUnsupportedAndNullArrayFallbackIsRawPayload(t *testing.T) {
	types := pgtype.NewMap()
	for _, test := range []struct {
		oid   uint32
		value any
	}{{pgtype.Int2ArrayOID, []int16{1, 2}}, {pgtype.NumericArrayOID, []pgtype.Numeric{{Int: nil, Valid: true}}}, {pgtype.Int4ArrayOID, []any{int32(1), nil}}} {
		raw, e := types.Encode(test.oid, pgtype.BinaryFormatCode, test.value, nil)
		if e != nil {
			t.Fatal(e)
		}
		want := base64.StdEncoding.EncodeToString(raw)
		if utf8.Valid(raw) {
			want = string(raw)
		}
		got, e := decodeCell(types, test.oid, pgtype.BinaryFormatCode, raw)
		if e != nil || got != want {
			t.Fatalf("OID%d got%#v err%v, source falls back to exact raw payload", test.oid, got, e)
		}
	}
}

func TestSourceOIDAndNumericNonfiniteUseRawFallback(t *testing.T) {
	types := pgtype.NewMap()
	for _, test := range []struct {
		oid   uint32
		value any
	}{{pgtype.OIDOID, uint32(12)}, {pgtype.NumericOID, pgtype.Numeric{NaN: true, Valid: true}}, {pgtype.NumericOID, pgtype.Numeric{InfinityModifier: pgtype.Infinity, Valid: true}}} {
		raw, e := types.Encode(test.oid, pgtype.BinaryFormatCode, test.value, nil)
		if e != nil {
			t.Fatal(e)
		}
		want := base64.StdEncoding.EncodeToString(raw)
		if utf8.Valid(raw) {
			want = string(raw)
		}
		got, e := decodeCell(types, test.oid, pgtype.BinaryFormatCode, raw)
		if e != nil || got != want {
			t.Fatalf("OID%d got%#v err%v want%q", test.oid, got, e, want)
		}
	}
}

func TestSourceSessionRetirementAssertions(t *testing.T) {
	for _, sql := range []string{"SET search_path TO other", "SET ROLE admin", "BEGIN", "START TRANSACTION", "LOCK TABLE t", "PREPARE p AS SELECT 1", "CREATE TEMP TABLE t (id int)", "SELECT set_config('search_path', 'x', false)", "SELECT pg_advisory_lock(1)", "SELECT pg_try_advisory_lock(1)", "SELECT pg_try_advisory_lock_shared(1, 2)", "SELECT * INTO TEMP t2 FROM t", "select id into temporary table t3 from t", "SELECT * INTO UNLOGGED t4 FROM t", "WITH x AS (SELECT 1) SELECT * INTO TEMP t5 FROM x"} {
		if !sqlutil.LeavesSessionState(sql) {
			t.Fatal(sql)
		}
	}
	for _, sql := range []string{"SELECT * FROM t", "UPDATE t SET a = 1", "CREATE TABLE t (id int)", `SELECT into_x, "intox" FROM t`} {
		if sqlutil.LeavesSessionState(sql) {
			t.Fatal(sql)
		}
	}
}

func TestSourceOneRoundTripSetupAssertions(t *testing.T) {
	for _, test := range []struct {
		schema  *string
		timeout *uint64
	}{{ptr("s"), ptr(uint64(10))}, {nil, nil}, {ptr("a"), nil}} {
		sql := sessionSetupSQL(test.schema, test.timeout)
		if !strings.HasSuffix(sql, "; SELECT pg_backend_pid()") || strings.Count(sql, "SELECT") != 1 {
			t.Fatal(sql)
		}
	}
}

func TestNativeCustomTypeKeepsOriginalTypeNameAndLabel(t *testing.T) {
	var queryPID, typePID atomic.Uint32
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT mood FROM custom_rows LIMIT 1001" {
			queryPID.Store(req.PID)
			return fixtureRows([]string{"mood"}, []uint32{60606}, []any{rawWireCell("happy")})
		}
		if strings.Contains(req.SQL, "pg_catalog.pg_type") && strings.Contains(req.SQL, "ANY($1::oid[])") {
			typePID.Store(req.PID)
			return fixtureRows([]string{"oid", "typname", "typtype", "typbasetype", "typelem"}, []uint32{pgtype.OIDOID, pgtype.TextOID, pgtype.TextOID, pgtype.OIDOID, pgtype.OIDOID}, []any{uint32(60606), "myMood", "e", uint32(0), uint32(0)})
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer d.Close(ctx, cfg.CacheKey())
	r, e := d.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT mood FROM custom_rows"})
	if e != nil {
		t.Fatal(e)
	}
	if len(r.Columns) != 1 || r.Columns[0].TypeHint == nil || *r.Columns[0].TypeHint != "myMood" || r.Rows[0][0] != "happy" {
		t.Fatalf("custom metadata/result %+v", r)
	}
	if typePID.Load() == 0 || typePID.Load() == queryPID.Load() {
		t.Fatal("unknown metadata must not share an occupied row-stream session")
	}
}

func TestNativeDomainAndDomainArrayUseSourceBaseTypeCompatibility(t *testing.T) {
	types := pgtype.NewMap()
	scalar, e := types.Encode(pgtype.Int8OID, pgtype.BinaryFormatCode, int64(9007199254740993), nil)
	if e != nil {
		t.Fatal(e)
	}
	array, e := types.Encode(pgtype.Int8ArrayOID, pgtype.BinaryFormatCode, []int64{1, 9007199254740993}, nil)
	if e != nil {
		t.Fatal(e)
	}
	binary.BigEndian.PutUint32(array[8:12], 60607)
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT scalar, array FROM domain_rows LIMIT 1001" {
			return fixtureRows([]string{"scalar", "array"}, []uint32{60607, 60608}, []any{rawWireCell(scalar), rawWireCell(array)})
		}
		if strings.Contains(req.SQL, "pg_catalog.pg_type") && strings.Contains(req.SQL, "ANY($1::oid[])") {
			return fixtureRows([]string{"oid", "typname", "typtype", "typbasetype", "typelem"}, []uint32{pgtype.OIDOID, pgtype.TextOID, pgtype.TextOID, pgtype.OIDOID, pgtype.OIDOID}, []any{uint32(60607), "myCount", "d", uint32(pgtype.Int8OID), uint32(0)}, []any{uint32(60608), "_myCount", "b", uint32(0), uint32(60607)}, []any{uint32(pgtype.Int8OID), "int8", "b", uint32(0), uint32(0)})
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer d.Close(ctx, cfg.CacheKey())
	r, e := d.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT scalar, array FROM domain_rows"})
	if e != nil {
		t.Fatal(e)
	}
	encoded, e := json.Marshal(r.Rows)
	if e != nil || string(encoded) != `[["9007199254740993",[1,9007199254740993]]]` || *r.Columns[0].TypeHint != "myCount" || *r.Columns[1].TypeHint != "_myCount" {
		t.Fatalf("source domain compatibility %s %+v %v", encoded, r.Columns, e)
	}
}
