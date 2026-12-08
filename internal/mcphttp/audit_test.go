package mcphttp

import (
	"context"
	"encoding/json"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"strings"
	"testing"
)

func TestSourceAuditHTTPRawPaginationAndOwnWorkspaceLessPrivacy(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	ctx := context.Background()
	repo := mcprepo.NewCallLog(f.store)
	ws, viewer, editor := "ws", "viewer", "editor"
	kind := "ui"
	insert := func(workspace, server, caller *string, tool string) {
		t.Helper()
		_, err := repo.Insert(ctx, mcp.NewCallLog{WorkspaceID: workspace, ServerID: server, Tool: tool, Direction: "outbound", CallerUserID: caller, CallerKind: &kind, ArgsRedactedJSON: "{}", Decision: "allowed", OK: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(nil, nil, &editor, "other-private")
	insert(nil, nil, &viewer, "own-private")
	insert(&ws, &server.ID, &editor, "hidden")
	response := f.request(t, "viewer", "GET", "/api/v1/mcp/audit?paged=true&limit=1", "")
	var page struct {
		Rows       []mcp.CallLogRow `json:"rows"`
		NextOffset int64            `json:"next_offset"`
		HasMore    bool             `json:"has_more"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != 200 || len(page.Rows) != 0 || page.NextOffset != 1 || !page.HasMore {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	response = f.request(t, "viewer", "GET", "/api/v1/mcp/audit?paged=true&limit=1&offset=1", "")
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Rows) != 1 || page.Rows[0].Tool != "own-private" || page.NextOffset != 2 || !page.HasMore {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	response = f.request(t, "viewer", "GET", "/api/v1/mcp/audit?paged=true&limit=1&offset=2", "")
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Rows) != 0 || page.HasMore {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	response = f.request(t, "root", "GET", "/api/v1/mcp/audit", "")
	var rows []mcp.CallLogRow
	if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || len(rows) != 3 {
		t.Fatal(response.Code, len(rows), err)
	}
	response = f.request(t, "viewer", "GET", "/api/v1/mcp/stats", "")
	var stats []mcp.ToolStats
	if err := json.Unmarshal(response.Body.Bytes(), &stats); err != nil || response.Code != 200 || len(stats) != 1 || stats[0].Tool != "own-private" {
		t.Fatal(response.Code, response.Body.String(), err)
	}
	// Source serde preserves AVG/error-rate f64 even when mathematically integral.
	if !strings.Contains(response.Body.String(), `"error_rate":0.0`) || !strings.Contains(response.Body.String(), `"avg_bytes":0.0`) {
		t.Fatal("source f64 wire kind lost", response.Body.String())
	}
}

func TestSourceMCPQueryExtraction(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, tc := range []struct{ path, detail string }{
		{"/mcp/audit?limit=", "limit: cannot parse integer from empty string"},
		{"/mcp/audit?offset=9223372036854775808", "offset: number too large to fit in target type"},
		{"/mcp/audit?paged=1", "paged: provided string was not `true` or `false`"},
		{"/mcp/audit?limit=1&limit=2", "duplicate field `limit`"},
		{"/mcp/approvals?status=pending&status=approved", "duplicate field `status`"},
		{"/mcp/policies?workspace_id=ws&workspace_id=ws", "duplicate field `workspace_id`"},
	} {
		response := f.request(t, "root", "GET", "/api/v1"+tc.path, "")
		if response.Code != 400 || response.Body.String() != "Failed to deserialize query string: "+tc.detail || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/plain") {
			t.Fatal(tc.path, response.Code, response.Body.String())
		}
	}
}

func TestSourceMCPFormQueryKeepsMalformedPercentAndUTF8Groups(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ encoded, decoded string }{
		{"a%GG+b%2B", "a%GG b+"},
		{"%E2%82", "�"},
		{"%ED%A0%80", "���"},
		{"%F0%90%80", "�"},
		{"%FF%FF", "��"},
	} {
		if got := formDecode(tc.encoded); got != tc.decoded {
			t.Fatalf("%s got %q want %q", tc.encoded, got, tc.decoded)
		}
	}
}
