package postgres

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestRunTracksNativePIDAppliesScopeTimeoutOffsetAndAutomaticCap(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT id FROM items LIMIT 3 OFFSET 4" {
			return fixtureRows([]string{"id"}, []uint32{pgtype.Int8OID}, []any{int64(9007199254740993)}, []any{int64(42)}, []any{int64(43)})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	var token model.CancelToken
	result, err := driver.RunTracked(ctx, cfg, model.QueryRequest{Statement: "SELECT id FROM items", MaxRows: ptr(uint64(2)), Offset: ptr(uint64(4)), Node: ptr("db:shop/table:items"), TimeoutMS: ptr(uint64(500))}, &token)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rows) != 2 || result.Rows[0][0] != "9007199254740993" || !result.Truncated || result.AutoLimited == nil || *result.AutoLimited != 2 || result.Stats.RowCount != 2 || len(result.Columns) != 1 || result.Columns[0].TypeHint == nil || *result.Columns[0].TypeHint != "INT8" {
		t.Fatalf("result %+v", result)
	}
	handle := token.Handle()
	if handle == nil || handle.Kind != model.PostgresBackendPID || handle.PID < 1001 {
		t.Fatalf("native handle %+v", handle)
	}
	setup := false
	for _, req := range f.seen() {
		if req.SQL == `SET search_path TO "shop"; SET statement_timeout = 500; SELECT pg_backend_pid()` {
			setup = true
			if int32(req.PID) != handle.PID {
				t.Fatal("cancel handle belongs to another native session")
			}
		}
	}
	if !setup {
		t.Fatal("whole per-run setup missing")
	}
}

func TestGovernedSetupFetchesBackendPIDInOneRoundTrip(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT 1 LIMIT 1" {
			return fixtureRows([]string{"one"}, []uint32{pgtype.Int4OID}, []any{int32(1)})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	cfg.Params = map[string]json.RawMessage{"__read_only_execution": json.RawMessage("true")}
	defer driver.Close(ctx, cfg.CacheKey())
	var token model.CancelToken
	result, err := driver.RunTracked(ctx, cfg, model.QueryRequest{
		Statement: "SELECT 1 LIMIT 1", Node: ptr("db:shop/table:items"), TimeoutMS: ptr(uint64(500)),
	}, &token)
	if err != nil || result.Stats.RowCount != 1 {
		t.Fatalf("governed read = %+v, %v", result, err)
	}
	const setupSQL = `BEGIN READ ONLY; SET search_path TO "shop"; SET LOCAL statement_timeout = 500; SELECT pg_backend_pid()`
	var setupPID uint32
	for _, request := range f.seen() {
		if request.SQL == "SELECT pg_backend_pid()" {
			t.Fatal("governed read used a separate PID lookup round trip")
		}
		if request.SQL == setupSQL {
			setupPID = request.PID
		}
	}
	if handle := token.Handle(); setupPID == 0 || handle == nil || handle.Kind != model.PostgresBackendPID || handle.PID != int32(setupPID) {
		t.Fatalf("governed setup PID = %d, cancel handle = %+v", setupPID, handle)
	}
}

func TestSingleRunDurationIncludesNativeSessionSetup(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT 1 LIMIT 1001" {
			return fixtureRows([]string{"one"}, []uint32{pgtype.Int4OID}, []any{int32(1)})
		}
		return unsupportedFixture(req)
	})
	f.mu.Lock()
	f.setupDelay = 30 * time.Millisecond
	f.mu.Unlock()
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer d.Close(ctx, cfg.CacheKey())
	r, e := d.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT 1"})
	if e != nil || r.Stats.DurationMS < 25 {
		t.Fatalf("source includes acquire/setup duration: %+v %v", r.Stats, e)
	}
}

func TestRunReturnsBeforeTimeoutResetCompletes(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT 1 LIMIT 1001" {
			return fixtureRows([]string{"one"}, []uint32{pgtype.Int4OID}, []any{int32(1)})
		}
		return unsupportedFixture(req)
	})
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	f.mu.Lock()
	f.resetGate = gate
	f.resetStarted = started
	f.mu.Unlock()
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer d.Close(ctx, cfg.CacheKey())
	done := make(chan error, 1)
	go func() {
		_, e := d.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT 1", TimeoutMS: ptr(uint64(500))})
		done <- e
	}()
	select {
	case e := <-done:
		close(gate)
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(250 * time.Millisecond):
		close(gate)
		<-done
		t.Fatal("response waited for background native timeout reset")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timeout reset never ran")
	}
}

func TestReadBudgetIsSharedAndKeepsFirstOversizedRow(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT budget" {
			return fixtureRows([]string{"n"}, []uint32{pgtype.Int4OID}, []any{int32(1)}, []any{int32(2)})
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer d.Close(ctx, cfg.CacheKey())
	l, e := d.lease(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer l.release()
	budget := model.NewByteBudget(58)
	first, e := readRows(ctx, l, "SELECT budget", 100, false, budget)
	if e != nil || len(first.result.Rows) != 2 || first.result.Truncated {
		t.Fatalf("first budget read %+v %v", first.result, e)
	}
	second, e := readRows(ctx, l, "SELECT budget", 100, false, budget)
	if e != nil || len(second.result.Rows) != 1 || !second.unread || second.result.TruncatedReason == nil || *second.result.TruncatedReason != model.TruncatedBytes {
		t.Fatalf("shared budget first-row exception %+v %v", second.result, e)
	}
	l.retire()
}

func TestExplicitLimitIsNotRewrittenAndNextRunResetsPooledScope(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == "SELECT value FROM items LIMIT 10 OFFSET 7" {
			return fixtureRows([]string{"value"}, []uint32{pgtype.Int4OID}, []any{int32(1)}, []any{int32(2)})
		}
		if req.SQL == "SELECT empty FROM items LIMIT 1001" {
			return fixtureRows([]string{"empty"}, []uint32{pgtype.TextOID})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	result, err := driver.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT value FROM items LIMIT 10 OFFSET 7", MaxRows: ptr(uint64(1)), Offset: ptr(uint64(999)), Node: ptr("shop")})
	if err != nil || !result.Truncated || result.AutoLimited != nil || len(result.Rows) != 1 {
		t.Fatalf("explicit cap %+v %v", result, err)
	}
	result, err = driver.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT empty FROM items"})
	if err != nil || len(result.Rows) != 0 || len(result.Columns) != 0 {
		t.Fatalf("source zero-row shape %+v %v", result, err)
	}
	seenReset := false
	for _, req := range f.seen() {
		if req.SQL == "RESET search_path; RESET statement_timeout; SELECT pg_backend_pid()" {
			seenReset = true
		}
	}
	if !seenReset {
		t.Fatal("pooled leftover scope/timeout not reset")
	}
}

func TestBatchUsesOneSessionAndStopsWithStructuredErroredEntry(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		switch req.SQL {
		case "SELECT 'a;b' AS s":
			return fixtureRows([]string{"s"}, []uint32{pgtype.TextOID}, []any{"a;b"})
		case "UPDATE public.t SET a=2":
			return wireResult{tag: "UPDATE 3"}
		case "SELECT missing LIMIT 3":
			return wireResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "42P01", Message: "missing fixture relation", Detail: "fixture detail", Hint: "fixture hint", Position: 5}}
		default:
			return unsupportedFixture(req)
		}
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	result, err := driver.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT 'a;b' AS s; UPDATE public.t SET a=2; SELECT missing; SELECT 99", MaxRows: ptr(uint64(2)), TimeoutMS: ptr(uint64(500))})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.MoreResults) != 2 || result.Rows[0][0] != "a;b" || result.MoreResults[0].RowsAffected == nil || *result.MoreResults[0].RowsAffected != 3 || !result.MoreResults[1].Errored || result.MoreResults[1].Message == nil || !strings.Contains(*result.MoreResults[1].Message, "SQLSTATE: 42P01") || !strings.Contains(*result.MoreResults[1].Message, "HINT: fixture hint") {
		t.Fatalf("batch %+v", result)
	}
	var pid uint32
	for _, req := range f.seen() {
		if strings.Contains(req.SQL, "SELECT 99") {
			t.Fatal("batch continued after first error")
		}
		if pid == 0 {
			pid = req.PID
		} else if pid != req.PID {
			t.Fatal("batch changed native session")
		}
	}
}

func TestTrustedReadOnlyFlagUsesNativeBarrierAndRollsBackHiddenMutation(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if strings.Contains(req.SQL, "WITH hidden AS") {
			if !req.ReadOnly {
				t.Error("hidden mutation reached native server outside read-only transaction")
			}
			return wireResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "25006", Message: "cannot execute INSERT in a read-only transaction"}}
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	cfg.Params["__read_only_execution"] = json.RawMessage(`true`)
	defer driver.Close(ctx, cfg.CacheKey())
	_, err := driver.Run(ctx, cfg, model.QueryRequest{Statement: "WITH hidden AS (INSERT INTO t VALUES (1) RETURNING *) SELECT * FROM hidden", Node: ptr("shop"), TimeoutMS: ptr(uint64(250)), ReadOnly: false})
	if err == nil || !strings.Contains(err.Error(), "25006") {
		t.Fatalf("native readonly error missing: %v", err)
	}
	begin, rollback := false, false
	for _, req := range f.seen() {
		if req.SQL == `BEGIN READ ONLY; SET search_path TO "shop"; SET LOCAL statement_timeout = 250; SELECT pg_backend_pid()` {
			begin = true
		}
		if strings.EqualFold(req.SQL, "ROLLBACK") {
			rollback = true
		}
	}
	if !begin || !rollback {
		t.Fatalf("native transaction not rolled back: begin %v rollback %v", begin, rollback)
	}
}
