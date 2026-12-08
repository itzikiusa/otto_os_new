package postgres

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestCompletionBuildsNativeCatalogSnapshotRanksAndCachesCopies(t *testing.T) {
	var reads atomic.Int32
	f := newWireFixture(t, func(req wireRequest) wireResult {
		reads.Add(1)
		switch req.SQL {
		case sqlCompletionSchemas:
			return fixtureRows([]string{"schema"}, []uint32{pgtype.TextOID}, []any{"public"}, []any{"shop"})
		case sqlCompletionTables:
			return fixtureRows([]string{"name", "kind"}, []uint32{pgtype.TextOID, pgtype.TextOID}, []any{"Orders", "BASE TABLE"}, []any{"totals", "VIEW"})
		case sqlCompletionColumns:
			return fixtureRows([]string{"table", "column", "type"}, []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.TextOID}, []any{"Orders", "ID", "bigint"}, []any{"Orders", "customer", "text"}, []any{"orphan", "amount", "numeric(20,4)"})
		case sqlCompletionRoutines:
			return fixtureRows([]string{"name", "kind"}, []uint32{pgtype.TextOID, pgtype.TextOID}, []any{"aggregate_total", "a"}, []any{"refresh_totals", "p"})
		case sqlCompletionRanks:
			return fixtureRows([]string{"table", "column", "primary", "unique"}, []uint32{pgtype.TextOID, pgtype.TextOID, pgtype.BoolOID, pgtype.BoolOID}, []any{"orders", "id", false, false}, []any{"ORDERS", "ID", false, true}, []any{"Orders", "Id", true, true})
		default:
			return unsupportedFixture(req)
		}
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	defer driver.Close(ctx, cfg.CacheKey())
	request := model.CompletionContext{Prefix: "SELECT ", Database: ptr("shop")}
	if _, err := driver.Completion(ctx, cfg, request); err != nil {
		t.Fatal(err)
	}
	snapshot := driver.CachedCompletionSnapshot(cfg, "shop")
	if snapshot == nil || len(snapshot.Databases) != 2 || len(snapshot.Objects) != 3 || snapshot.Objects[0].Fields[0].Rank != model.RankPK || snapshot.Objects[1].Kind != model.ObjView || snapshot.Objects[2].Name != "orphan" || len(snapshot.Routines) != 2 || !snapshot.Routines[0].IsFunction || snapshot.Routines[1].IsFunction {
		t.Fatalf("native snapshot %+v", snapshot)
	}
	if reads.Load() != 5 {
		t.Fatalf("catalog read count %d", reads.Load())
	}
	snapshot.Objects[0].Fields[0].Name = "caller mutation"
	if _, err := driver.Completion(ctx, cfg, request); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 5 || driver.CachedCompletionSnapshot(cfg, "shop").Objects[0].Fields[0].Name != "ID" {
		t.Fatal("snapshot not cached or mutable through caller")
	}
	for _, req := range f.seen() {
		if req.SQL != sqlCompletionSchemas && (len(req.Params) != 1 || string(req.Params[0]) != "shop") {
			t.Fatalf("unbound completion scope %+v", req)
		}
	}
	driver.InvalidateCompletionCache(ctx, cfg)
	if driver.CachedCompletionSnapshot(cfg, "shop") != nil {
		t.Fatal("invalidated snapshot survived")
	}
	if _, err := driver.Completion(ctx, cfg, request); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 10 {
		t.Fatalf("invalidated catalog did not rebuild: %d", reads.Load())
	}
}

func TestCompletionFailureIsNegativelyCachedAndCloseInvalidates(t *testing.T) {
	var reads atomic.Int32
	f := newWireFixture(t, func(req wireRequest) wireResult {
		reads.Add(1)
		return unsupportedFixture(req)
	})
	driver := newFixtureDriver(t)
	ctx := fixtureContext(t)
	cfg := f.config()
	request := model.CompletionContext{Prefix: "SEL", Database: ptr("shop")}
	for range 2 {
		response, err := driver.Completion(ctx, cfg, request)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range response.Items {
			if strings.EqualFold(item.Label, "SELECT") {
				found = true
			}
		}
		if !found {
			t.Fatal("catalog failure removed static PostgreSQL keywords")
		}
	}
	if reads.Load() != 1 {
		t.Fatalf("negative snapshot rebuilt: %d", reads.Load())
	}
	driver.Close(ctx, cfg.CacheKey())
	if driver.CachedCompletionSnapshot(cfg, "shop") != nil {
		t.Fatal("close retained completion snapshot")
	}
}
