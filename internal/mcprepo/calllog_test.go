package mcprepo

import (
	"otto/internal/mcp"
	"testing"
)

func TestSourceWorkspaceLessOttoAuditRowsAreOnlyTheCallersOwn(t *testing.T) {
	repo := NewCallLog(fixture(t))
	entries := []mcp.NewCallLog{
		{Tool: "mine", Direction: "inbound", CallerUserID: ptr("me"), Decision: "allowed", OK: true},
		{Tool: "theirs", Direction: "inbound", CallerUserID: ptr("other"), Decision: "allowed", OK: true},
		{Tool: "managed", Direction: "outbound", ServerID: ptr("server"), CallerUserID: ptr("other"), Decision: "allowed", OK: true},
		{WorkspaceID: ptr("ws"), Tool: "workspace", Direction: "outbound", CallerUserID: ptr("other"), Decision: "allowed", OK: true},
		{WorkspaceID: ptr("other-ws"), Tool: "elsewhere-own", Direction: "inbound", CallerUserID: ptr("me"), Decision: "allowed", OK: true},
		{WorkspaceID: ptr("other-ws"), ServerID: ptr("other-server"), Tool: "elsewhere-server", Direction: "outbound", CallerUserID: ptr("other"), Decision: "allowed", OK: true},
	}
	for _, entry := range entries {
		entry.ArgsRedactedJSON = "{}"
		entry.CallerSessionID = ptr(*entry.CallerUserID + "-session")
		if _, err := repo.Insert(bg, entry); err != nil {
			t.Fatal(err)
		}
	}
	ids := []string{"ws"}
	query := CallLogQuery{WorkspaceIDs: &ids, CallerUserID: ptr("me")}
	rows, err := repo.List(bg, query)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.Tool == "theirs" || row.Tool == "elsewhere-own" || row.Tool == "elsewhere-server" {
			t.Fatal("other user's workspace-less Otto row leaked")
		}
	}
	stats, err := repo.Stats(bg, &ids, ptr("me"))
	if err != nil || len(stats) != 3 {
		t.Fatal(stats, err)
	}
	root, err := repo.List(bg, CallLogQuery{})
	if err != nil || len(root) != 6 {
		t.Fatal(root, err)
	}
	empty := []string{}
	if rows, err := repo.List(bg, CallLogQuery{WorkspaceIDs: &empty, CallerUserID: ptr("me")}); err != nil || len(rows) != 0 {
		t.Fatal("explicit empty scope leaked null workspace", rows, err)
	}
}
func TestSourceAuditInsertFinalizeDecisionAndStats(t *testing.T) {
	repo := NewCallLog(fixture(t))
	entry := mcp.NewCallLog{WorkspaceID: ptr("ws"), ServerID: ptr("server"), ServerName: ptr("fixture"), Tool: "fixture", Direction: "outbound", CallerUserID: ptr("u"), CallerKind: ptr("ui"), ArgsRedactedJSON: "{}", Decision: "allowed", CallerSessionID: ptr("s1")}
	id, err := repo.Insert(bg, entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Finalize(bg, id, true, nil, ptr(int64(12)), ptr(int64(100)), ptr(int64(7))); err != nil {
		t.Fatal(err)
	}
	entry.Decision = "denied"
	if _, err := repo.Insert(bg, entry); err != nil {
		t.Fatal(err)
	}
	entry.Decision = "pending_approval"
	if _, err := repo.Insert(bg, entry); err != nil {
		t.Fatal(err)
	}
	entry.Decision = "dry_run"
	entry.DryRun = true
	entry.OK = true
	if _, err := repo.Insert(bg, entry); err != nil {
		t.Fatal(err)
	}
	stats, err := repo.Stats(bg, nil, nil)
	if err != nil || len(stats) != 1 || stats[0].Calls != 2 || stats[0].Errors != 0 || stats[0].TotalBytes != 100 || stats[0].MaxLatencyMS != 12 || stats[0].AverageLatencyMS != 6 || stats[0].AverageBytes != 50 {
		t.Fatal("source aggregate filters/zero defaults changed", stats, err)
	}
	if err := repo.FinalizeDecision(bg, id, "denied", "revoked before delivery"); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.List(bg, CallLogQuery{Decision: ptr("denied")})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	found := false
	for _, row := range rows {
		if row.ID == id {
			found = true
			if row.OK || row.DecisionReason == nil || *row.DecisionReason != "revoked before delivery" || row.CallerSessionID == nil || *row.CallerSessionID != "s1" {
				t.Fatal(row)
			}
		}
	}
	if !found {
		t.Fatal("finalize created a duplicate row instead of rewriting original")
	}
}
