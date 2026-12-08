package postgres

import (
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"github.com/jackc/pgx/v5/pgtype"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSourceRegressionArrayLowerBoundMatchesSQLxFallback(t *testing.T) {
	types := pgtype.NewMap()
	raw, e := types.Encode(pgtype.Int4ArrayOID, pgtype.BinaryFormatCode, []int32{7, 8}, nil)
	if e != nil {
		t.Fatal(e)
	}
	binary.BigEndian.PutUint32(raw[16:20], 0) // Valid PostgreSQL array starting at zero.
	got, e := decodeCell(types, pgtype.Int4ArrayOID, pgtype.BinaryFormatCode, raw)
	// sqlx-postgres0.9.0 types/array.rs229-233 rejects lower!=1, so its
	// concrete Vec<i32> branch fails and postgres.rs2246 raw fallback applies.
	if e != nil || !reflect.DeepEqual(got, rawFallback(raw)) {
		t.Fatalf("source lower-bound fallback mismatch: got %#v want %#v err %v", got, rawFallback(raw), e)
	}
}
func TestSourceRegressionExpandedDateYearKeepsChronoSign(t *testing.T) {
	types := pgtype.NewMap()
	date := pgtype.Date{Time: time.Date(10000, 1, 2, 0, 0, 0, 0, time.UTC), Valid: true}
	raw, e := types.Encode(pgtype.DateOID, pgtype.BinaryFormatCode, date, nil)
	if e != nil {
		t.Fatal(e)
	}
	got, e := decodeCell(types, pgtype.DateOID, pgtype.BinaryFormatCode, raw)
	// Source pg_cell Date uses chrono NaiveDate::to_string; its Display
	// explicitly prefixes '+' above9999 (chrono naive/date/mod.rs2296+).
	if e != nil || got != "+10000-01-02" {
		t.Fatalf("expanded source date changed: got %#v err %v", got, e)
	}
}
func TestSourceRegressionEvictionKeepsCapturedPoolUsable(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult { return unsupportedFixture(req) })
	d := newFixtureDriver(t)
	cfg := f.config()
	ctx := fixtureContext(t)
	captured, e := d.pool(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer captured.release()
	defer d.Close(ctx, cfg.CacheKey())
	if n := d.EvictIdle(ctx, 0); n != 1 {
		t.Fatal(n)
	}
	until := time.Now().Add(time.Second)
	for !captured.closed.Load() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	// Source pool() returns a cloned Arc. EvictIdle drops only cache ownership,
	// and a caller between obtaining that pool and acquiring a session remains
	// able to acquire; postgres.rs535-548 explicitly forbids eager close.
	session, e := acquire(ctx, captured)
	if e != nil {
		t.Fatalf("cache-only idle eviction closed captured native pool: %v", e)
	}
	session.Release()
}
func TestSourceRegressionCommentOnlySQLUsesNativeFallback(t *testing.T) {
	statement := "-- source comment-only request"
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == statement {
			return wireResult{tag: "SELECT 0"}
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	cfg := f.config()
	ctx := fixtureContext(t)
	defer d.Close(ctx, cfg.CacheKey())
	_, e := d.Run(ctx, cfg, model.QueryRequest{Statement: statement})
	// Source run_tracked postgres.rs692 falls back to the original nonempty
	// text when the splitter produces no spans; it is sent to the native driver.
	if e != nil && strings.Contains(e.Error(), "invalid: empty statement") {
		t.Fatalf("source native comment-only request rejected by rewrite: %v", e)
	}
	seen := false
	for _, r := range f.seen() {
		seen = seen || r.SQL == statement
	}
	if !seen {
		t.Fatal("source native fallback never reached backend", e)
	}
}

func TestSourceRegressionJSONSurrogatesUseSourceRawFallback(t *testing.T) {
	raw := []byte(`{"x":"\ud800"}`)
	got, e := decodeCell(pgtype.NewMap(), pgtype.JSONOID, pgtype.TextFormatCode, raw)
	// SQLx Json<Value> delegates serde_json::from_slice, whose lone-surrogate
	// failure falls through the source pg_value_to_json cascade to raw text.
	if e != nil || !reflect.DeepEqual(got, rawFallback(raw)) {
		t.Fatalf("source invalid Unicode JSON changed: got %#v want %#v err %v", got, rawFallback(raw), e)
	}
}
func TestSourceRegressionNestedCommentsUseSourceTokenizerPaging(t *testing.T) {
	statement := "SELECT id /* outer /* inner */ LIMIT */ FROM t"
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if strings.HasPrefix(req.SQL, "SELECT id") {
			return fixtureRows([]string{"id"}, []uint32{pgtype.Int4OID}, []any{int32(1)})
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	cfg := f.config()
	ctx := fixtureContext(t)
	defer d.Close(ctx, cfg.CacheKey())
	r, e := d.Run(ctx, cfg, model.QueryRequest{Statement: statement})
	// types.rs1217 uses sqlparser GenericDialect. Its supports_nested_comments
	// is true, so LIMIT is inside a single comment token and does not suppress
	// source injection. The rewrite's fallback lexer stops at the inner */.
	if e != nil || r.AutoLimited == nil {
		t.Fatalf("nested comment source paging lost: auto %#v err %v", r.AutoLimited, e)
	}
	found := false
	for _, req := range f.seen() {
		found = found || req.SQL == statement+" LIMIT 1001"
	}
	if !found {
		t.Fatal("source nested-comment limit not sent")
	}
}

func TestSourceRegressionSourceEnvironmentCAIsPreserved(t *testing.T) {
	cert, _ := testwire.Certificate(t, "127.0.0.1")
	caPath := filepath.Join(t.TempDir(), "fixture-ca.pem")
	if e := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PGSSLROOTCERT", caPath)
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "absent-passfile"))
	cfg := fixtureConfig()
	cfg.TLS.Mode = dbconfig.Required
	cfg.TLS.Verify = true
	options, e := configForPool(cfg)
	if e != nil {
		t.Fatal(e)
	}
	parsed, e := x509.ParseCertificate(cert.Certificate[0])
	if e != nil {
		t.Fatal(e)
	}
	// Source PgConnectOptions::new reads PGSSLROOTCERT and build_pool only
	// overrides it when inline material is present. No inline CA is supplied.
	if _, e = parsed.Verify(x509.VerifyOptions{Roots: options.ConnConfig.TLSConfig.RootCAs, DNSName: "127.0.0.1"}); e != nil {
		t.Fatalf("source environment trust anchor was discarded: %v", e)
	}
}

func TestTemporalValuesOutsideChronoRangeUseRawFallback(t *testing.T) {
	types := pgtype.NewMap()
	value := pgtype.Date{Time: time.Date(262143, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true}
	raw, e := types.Encode(pgtype.DateOID, pgtype.BinaryFormatCode, value, nil)
	if e != nil {
		t.Fatal(e)
	}
	got, e := decodeCell(types, pgtype.DateOID, pgtype.BinaryFormatCode, raw)
	if e != nil || !reflect.DeepEqual(got, rawFallback(raw)) {
		t.Fatalf("source Chrono range bypassed: got %#v want %#v err %v", got, rawFallback(raw), e)
	}
}

func TestPoolOperationReferencesCloseOnlyAfterLastRelease(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult { return unsupportedFixture(req) })
	d := newFixtureDriver(t)
	cfg := f.config()
	ctx := fixtureContext(t)
	first, e := d.pool(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer first.release()
	second, e := d.pool(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer second.release()
	if first.nativePool != second.nativePool {
		t.Fatal("operation refs did not share source pool")
	}
	if d.EvictIdle(ctx, 0) != 1 || first.closed.Load() {
		t.Fatal("cache eviction closed captured refs")
	}
	first.release()
	if second.closed.Load() {
		t.Fatal("first release closed second operation")
	}
	session, e := acquire(ctx, second)
	if e != nil {
		t.Fatal(e)
	}
	session.Release()
	second.release()
	if !second.closed.Load() {
		t.Fatal("last operation left uncached pool open")
	}
}
