package postgres

import (
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestRowExportDeclinesUnboundedTextBeforeExecute(t *testing.T) {
	const statement = "SELECT 'fixture'::text AS sample"
	f := newWireFixture(t, func(req wireRequest) wireResult {
		return unsupportedFixture(req)
	})
	var describes atomic.Int32
	f.mu.Lock()
	f.describeStatement = func(sql string) []pgproto3.FieldDescription {
		if sql != statement {
			t.Errorf("described %q, want %q", sql, statement)
		}
		describes.Add(1)
		return []pgproto3.FieldDescription{{Name: []byte("sample"), DataTypeOID: pgtype.TextOID, TypeModifier: -1}}
	}
	f.mu.Unlock()
	driver := newFixtureDriver(t)
	ctx, cfg := fixtureContext(t), f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	emitted := false
	stream, err := driver.StreamExportRows(ctx, cfg, statement, nil, nil,
		func([]string) error { emitted = true; return nil },
		func([]any) error { emitted = true; return nil })
	if err != nil || stream.Admitted || emitted || describes.Load() != 1 {
		t.Fatalf("declining export streamed data: %+v; descriptions=%d; emitted=%v; error=%v", stream, describes.Load(), emitted, err)
	}
	for _, request := range f.seen() {
		if request.SQL == statement {
			t.Fatal("unbounded text SELECT was executed before fallback")
		}
	}
}

func TestRowExportCapsRowsAndKeepsWideIntegerAndLongCell(t *testing.T) {
	const statement = "SELECT id, note FROM fixture"
	long := strings.Repeat("x", 24577)
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL != statement {
			return unsupportedFixture(req)
		}
		if !req.ReadOnly {
			t.Error("export did not execute in its read-only transaction")
		}
		return fixtureRows([]string{"id", "note"}, []uint32{pgtype.Int8OID, pgtype.VarcharOID},
			[]any{int64(9007199254740993), long}, []any{int64(3), nil})
	})
	f.mu.Lock()
	f.describeStatement = func(string) []pgproto3.FieldDescription {
		return []pgproto3.FieldDescription{
			{Name: []byte("id"), DataTypeOID: pgtype.Int8OID, TypeModifier: -1},
			{Name: []byte("note"), DataTypeOID: pgtype.VarcharOID, TypeModifier: 24581},
		}
	}
	f.mu.Unlock()
	driver := newFixtureDriver(t)
	ctx, cfg := fixtureContext(t), f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	var rows uint64
	stream, err := driver.StreamExportRows(ctx, cfg, statement, nil, ptr(uint64(1)),
		func(names []string) error {
			if len(names) != 2 || names[0] != "id" || names[1] != "note" {
				t.Errorf("wrong ordered fields: %v", names)
			}
			return nil
		},
		func(row []any) error {
			rows++
			expected, _ := json.Marshal([]any{"9007199254740993", long})
			actual, _ := json.Marshal(row)
			if string(actual) != string(expected) {
				t.Errorf("incorrect typed row, %d encoded bytes", len(actual))
			}
			return nil
		})
	if err != nil || !stream.Admitted || stream.Rows != 1 || rows != 1 {
		t.Fatalf("bad streamed result %+v, rows=%d err=%v", stream, rows, err)
	}
	executed := 0
	for _, request := range f.seen() {
		if request.SQL == statement {
			executed++
		}
	}
	if executed != 1 {
		t.Fatalf("statement executed %d times, want 1", executed)
	}
}

func TestRowExportDoesNotExecuteWhenMetadataConsumerCloses(t *testing.T) {
	const statement = "SELECT id FROM fixture"
	f := newWireFixture(t, func(req wireRequest) wireResult {
		return unsupportedFixture(req)
	})
	f.mu.Lock()
	f.describeStatement = func(string) []pgproto3.FieldDescription {
		return []pgproto3.FieldDescription{{Name: []byte("id"), DataTypeOID: pgtype.Int4OID, TypeModifier: -1}}
	}
	f.mu.Unlock()
	driver := newFixtureDriver(t)
	ctx, cfg := fixtureContext(t), f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	closed := errors.New("fixture consumer closed")
	_, err := driver.StreamExportRows(ctx, cfg, statement, nil, nil,
		func([]string) error { return closed },
		func([]any) error { t.Error("row delivered after refusal"); return nil })
	if !errors.Is(err, closed) {
		t.Fatalf("did not surface broken consumer: %v", err)
	}
	for _, request := range f.seen() {
		if request.SQL == statement {
			t.Fatal("statement executed despite the broken consumer")
		}
	}
}

func TestRowExportDiscardsTheExactLeaseOnConsumerError(t *testing.T) {
	const statement = "SELECT id FROM fixture"
	f := newWireFixture(t, func(req wireRequest) wireResult {
		if req.SQL == statement {
			return fixtureRows([]string{"id"}, []uint32{pgtype.Int4OID}, []any{int32(1)}, []any{int32(2)})
		}
		return unsupportedFixture(req)
	})
	f.mu.Lock()
	f.describeStatement = func(string) []pgproto3.FieldDescription {
		return []pgproto3.FieldDescription{{Name: []byte("id"), DataTypeOID: pgtype.Int4OID, TypeModifier: -1}}
	}
	f.mu.Unlock()
	driver := newFixtureDriver(t)
	ctx, cfg := fixtureContext(t), f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	closed := errors.New("fixture disconnected after metadata")
	_, err := driver.StreamExportRows(ctx, cfg, statement, nil, nil,
		func([]string) error { return nil }, func([]any) error { return closed })
	if !errors.Is(err, closed) {
		t.Fatalf("stream did not return the consumer error: %v", err)
	}
	next, err := driver.StreamExportRows(ctx, cfg, statement, nil, nil,
		func([]string) error { return nil }, func([]any) error { return nil })
	if err != nil || next.Rows != 2 {
		t.Fatalf("subsequent export failed: %+v, %v", next, err)
	}
	var executes []uint32
	for _, request := range f.seen() {
		if request.SQL == statement {
			executes = append(executes, request.PID)
		}
	}
	f.mu.Lock()
	cancels := append([]uint32(nil), f.cancels...)
	f.mu.Unlock()
	if len(executes) != 2 || executes[0] == executes[1] || len(cancels) != 1 || cancels[0] != executes[0] {
		t.Fatalf("unexpected native execute/cancel ownership: executes=%v cancels=%v", executes, cancels)
	}
}
