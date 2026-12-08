package mcphttp

import (
	"encoding/json"
	"net/http"
	"testing"

	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

func TestMountedMCPPendingReadsHideElapsedApprovalsBeforeLimit(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO mcp_approvals
		(id, workspace_id, kind, title, status, created_at, expires_at)
		VALUES ('elapsed','ws','human_ask','Elapsed fixture','pending','2020-01-03T00:00:00Z','2000-01-01T00:00:00Z'),
		       ('future','ws','human_ask','Scheduled fixture','pending','2020-01-02T00:00:00Z','9999-12-31T00:00:00Z'),
		       ('no-deadline','ws','human_ask','Open fixture','pending','2020-01-01T00:00:00Z',NULL)`); err != nil {
		t.Fatal(err)
	}
	repo := mcprepo.NewApprovals(f.store)
	pending := "pending"
	workspaces := []string{"ws"}
	rows, err := repo.List(ctx, &workspaces, &pending, 1)
	if err != nil || len(rows) != 1 || rows[0].ID != "future" {
		t.Fatal("elapsed row consumed the pending list limit", err)
	}

	const path = "/api/v1/mcp/approvals"
	for _, actor := range []string{"root", "viewer"} {
		response := f.request(t, actor, http.MethodGet, path+"?status=pending", "")
		var visible []mcp.ApprovalRow
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &visible) != nil ||
			len(visible) != 2 || visible[0].ID != "future" || visible[1].ID != "no-deadline" {
			t.Fatalf("unexpected pending rows for %s, status=%d", actor, response.Code)
		}
		response = f.request(t, actor, http.MethodGet, path+"/count?status=pending", "")
		var total struct {
			Count int64 `json:"count"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &total) != nil || total.Count != 2 {
			t.Fatalf("pending count disagreed for %s, status=%d count=%d", actor, response.Code, total.Count)
		}
	}

	for _, suffix := range []string{"?status=expired", "/count?status=expired"} {
		if response := f.request(t, "viewer", http.MethodGet, path+suffix, ""); response.Code != http.StatusOK {
			t.Fatalf("expired history request returned %d", response.Code)
		}
	}
	elapsed, err := repo.Get(ctx, "elapsed")
	if err != nil || elapsed.Status != "pending" || elapsed.DecidedBy != nil {
		t.Fatal("approval reads changed the stored approval", err)
	}
}
