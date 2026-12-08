package postgres

import (
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestCancelSaturatedPoolUsesIndependentConnectionAndBoundPID(t *testing.T) {
	called := make(chan wireRequest, 1)
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == sqlCancelBackend {
			called <- req
			return fixtureRows([]string{"cancelled"}, []uint32{pgtype.BoolOID}, []any{false})
		}
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	pool, err := driver.pool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.release()
	var busyPIDs []uint32
	for range 4 {
		conn, err := pool.pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		busyPIDs = append(busyPIDs, conn.Conn().PgConn().PID())
	}
	started := time.Now()
	if err := driver.Cancel(ctx, cfg, model.QueryHandle{Kind: model.PostgresBackendPID, PID: 7788}); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("cancel waited for full pool queue")
	}
	select {
	case req := <-called:
		for _, pid := range busyPIDs {
			if req.PID == pid {
				t.Fatal("cancel used a busy query connection")
			}
		}
		if len(req.Params) != 1 {
			t.Fatalf("cancel argument count %+v", req)
		}
		if len(req.Formats) > 0 && req.Formats[0] == 1 {
			if len(req.Params[0]) != 4 || binary.BigEndian.Uint32(req.Params[0]) != 7788 {
				t.Fatalf("cancel binary PID %+v", req.Params)
			}
		} else if string(req.Params[0]) != "7788" {
			t.Fatalf("cancel text PID %+v", req.Params)
		}
	default:
		t.Fatal("native cancellation was never sent")
	}
}

func TestCancelUnknownHandleAndNativeFailureRemainBestEffort(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		return wireResult{failure: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "42501", Message: "cancel forbidden by native fixture"}}
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	if err := driver.Cancel(ctx, cfg, model.QueryHandle{Kind: model.PostgresBackendPID, PID: 1}); err != nil {
		t.Fatal(err)
	}
	if len(f.seen()) != 0 {
		t.Fatal("cancel created a pool for uncached handle")
	}
	if ref, err := driver.pool(ctx, cfg); err != nil {
		t.Fatal(err)
	} else {
		ref.release()
	}
	if err := driver.Cancel(ctx, cfg, model.QueryHandle{Kind: model.MysqlConnID, ID: 1}); err != nil {
		t.Fatal(err)
	}
	if len(f.seen()) != 0 {
		t.Fatal("foreign engine handle reached PostgreSQL")
	}
	if err := driver.Cancel(ctx, cfg, model.QueryHandle{Kind: model.PostgresBackendPID, PID: 1}); err != nil {
		t.Fatalf("source ignores cancellation failures: %v", err)
	}
	if len(f.seen()) != 1 {
		t.Fatal("native cancellation failure was not exercised")
	}
}

func TestDetachCapturesOnlyOldPoolGeneration(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult { return unsupportedFixture(req) })
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	old, err := driver.pool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer old.release()
	detached := driver.Detach(cfg.CacheKey())
	if detached == nil {
		t.Fatal("detach discarded pool ownership")
	}
	replacement, err := driver.pool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.release()
	if replacement.nativePool == old.nativePool {
		t.Fatal("removed generation was reused")
	}
	detached.Close(ctx, cfg.CacheKey())
	if !old.closed.Load() || replacement.closed.Load() {
		t.Fatal("closing detached generation touched replacement pool")
	}
	if ready, ok := driver.pools.GetReady(cfg.CacheKey()); !ok || ready != replacement.nativePool {
		t.Fatal("replacement removed by detached close")
	}
}

func TestLifecycleRetirementCancelsActiveNativeRead(t *testing.T) {
	started, gate := make(chan struct{}), make(chan struct{})
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if strings.HasPrefix(req.SQL, "SELECT slow") {
			out := fixtureRows([]string{"id"}, []uint32{pgtype.Int4OID}, []any{int32(1)})
			out.before = func() { close(started); <-gate }
			return out
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	cfg.Lifecycle = model.NewLifecycle()
	defer d.Close(ctx, cfg.CacheKey())
	done := make(chan error, 1)
	go func() { _, e := d.Run(ctx, cfg, model.QueryRequest{Statement: "SELECT slow"}); done <- e }()
	select {
	case <-started:
	case <-ctx.Done():
		close(gate)
		t.Fatal("native query never started")
	}
	cfg.Lifecycle.Retire()
	select {
	case e := <-done:
		close(gate)
		if e == nil {
			t.Fatal("retired native operation returned success")
		}
	case <-time.After(time.Second):
		close(gate)
		t.Fatal("retirement failed to interrupt native read")
	}
	if _, e := d.Run(context.Background(), cfg, model.QueryRequest{Statement: "SELECT slow"}); e == nil {
		t.Fatal("retired generation admitted another operation")
	}
}

func TestRowCapRetainsBoundedSessionAndDiscardsExplicitUnboundedTail(t *testing.T) {
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if strings.HasPrefix(req.SQL, "SELECT n") {
			return fixtureRows([]string{"n"}, []uint32{pgtype.Int4OID}, []any{int32(1)}, []any{int32(2)})
		}
		return unsupportedFixture(req)
	})
	d := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer d.Close(ctx, cfg.CacheKey())
	run := func(sql string) int32 {
		var token model.CancelToken
		r, e := d.RunTracked(ctx, cfg, model.QueryRequest{Statement: sql, MaxRows: ptr(uint64(1))}, &token)
		if e != nil || !r.Truncated || len(r.Rows) != 1 {
			t.Fatalf("capped native result %+v %v", r, e)
		}
		h := token.Handle()
		if h == nil {
			t.Fatal("missing backend PID")
		}
		return h.PID
	}
	first := run("SELECT n")
	if again := run("SELECT n"); again != first {
		t.Fatal("server-bounded probe discarded a reusable native session")
	}
	if explicit := run("SELECT n LIMIT 10"); explicit != first {
		t.Fatal("explicit read did not reuse current session")
	}
	if replacement := run("SELECT n"); replacement == first {
		t.Fatal("unread explicit result survived in pool")
	}
}
