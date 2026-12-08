package dbviewer

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"otto/internal/core"
)

func TestAssistToolActualRedisKeyReadOnlyCapAndOrdinaryHistory(t *testing.T) {
	s, id, peer := queryFixture(t, false)
	registry := mustValue(NewAssistRegistry(s))
	registry.entries["aid"] = assistEntry{key: "private-key", connectionID: id, userID: "alice", node: testPtr("kdb:3")}
	ctx := context.Background()
	_, e := registry.QueryTool(ctx, "missing", "private-key", "GET fixture")
	assertErrorKind(t, e, core.NotFound, "db assist missing")
	for _, key := range []string{"", "wrong"} {
		_, e = registry.QueryTool(ctx, "aid", key, "GET fixture")
		assertErrorKind(t, e, core.Unauthorized, "")
	}
	result := mustValue(registry.QueryTool(ctx, "aid", "private-key", "SET fixture value"))
	if result.Error == nil || *result.Error != "read-only: writes/DDL are not allowed from the DB Assistant" || len(result.Rows) != 0 || result.Columns == nil {
		t.Fatal(result)
	}
	peer.mu.Lock()
	count := len(peer.commands)
	peer.mu.Unlock()
	if count != 0 {
		t.Fatal("refused tool query touched native driver")
	}
	result = mustValue(registry.QueryTool(ctx, "aid", "private-key", "GET fixture"))
	if result.Error != nil || !strings.Contains(fmt.Sprint(result.Rows), "db3 fixture@example.com") {
		t.Fatal(result)
	}
	// Source invokes ordinary Run: this must not silently adopt MCP masking.
	rows := mustValue(registry.QueryTool(ctx, "aid", "private-key", "LRANGE fixture 0 -1"))
	if len(rows.Rows) != 200 {
		t.Fatal(len(rows.Rows))
	}
	history := mustValue(s.repository.ListHistory(ctx, id, 100))
	if len(history) != 2 || history[0].UserID == nil || *history[0].UserID != "alice" {
		t.Fatal(history)
	}
	failed := mustValue(registry.QueryTool(ctx, "aid", "private-key", "EXISTS fixture"))
	if failed.Error == nil || failed.Rows == nil || failed.Columns == nil {
		t.Fatal(failed)
	}
}
