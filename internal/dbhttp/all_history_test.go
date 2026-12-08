package dbhttp

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbviewer"
	"testing"
)

func TestAllHistoryWorkspaceNonRootSeesOwnEntriesOnRootCreatedConnectionsWithoutLeaks(t *testing.T) {
	h, _, call := handlerFixture(t)
	store := h.(*handler).o.Store
	ctx := context.Background()

	// Remove the default alice-created fixture connection so every connection
	// in this test is root-provisioned, matching connectionshttp creation rules.
	_, e := store.Writer.Exec(`DELETE FROM connections`)
	ok(t, e)
	_, e = store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w2','other','/other','2026-01-01T00:00:00Z')`)
	ok(t, e)

	connRepo := connectionsrepo.New(store)
	accessRepo := access.NewResourceAccessRepo(store)
	histRepo := dbviewer.NewRepository(store)
	rootActor := access.AccessActor{RealUserID: "root"}

	setPolicy := func(connID string, p access.AccessPolicy) {
		t.Helper()
		cur := must(accessRepo.GetPolicy(ctx, access.Connection, connID))
		_, err := accessRepo.PutPolicy(ctx, p, cur.Revision, rootActor)
		ok(t, err)
	}

	// 1. Root-created global legacy connection (matches POST /workspaces/{wid}/connections + legacy share).
	sharedLegacy := must(connRepo.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: nil,
		Name:        "shared-legacy",
		Kind:        connectionsrepo.Redis,
		Params:      json.RawMessage(`{"host":"127.0.0.1"}`),
		CreatedBy:   "root",
	}))
	setPolicy(sharedLegacy.ID, access.AccessPolicy{
		Kind:       access.Connection,
		ResourceID: sharedLegacy.ID,
		Mode:       access.Legacy,
		Rules:      []access.AccessRule{},
	})

	// 2. Root-created workspace-scoped enforced connection delegated to alice (discover + db_query).
	delegatedEnforced := must(connRepo.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: ptr("w"),
		Name:        "delegated-enforced",
		Kind:        connectionsrepo.Postgres,
		Params:      json.RawMessage(`{"host":"127.0.0.1"}`),
		CreatedBy:   "root",
	}))
	setPolicy(delegatedEnforced.ID, access.AccessPolicy{
		Kind:       access.Connection,
		ResourceID: delegatedEnforced.ID,
		Mode:       access.Enforced,
		Rules: []access.AccessRule{{
			ID:          "allow-alice",
			SubjectKind: access.SubjectUser,
			SubjectID:   "alice",
			Effect:      access.Allow,
			Operations:  []string{"discover", "db_query"},
		}},
	})

	// 3. Root-created workspace-scoped enforced connection without alice access (trigger default: enforced, empty rules).
	privateEnforced := must(connRepo.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: ptr("w"),
		Name:        "private-enforced",
		Kind:        connectionsrepo.Mysql,
		Params:      json.RawMessage(`{"host":"127.0.0.1"}`),
		CreatedBy:   "root",
	}))

	// 4. Root-created workspace-scoped enforced connection with discover only (no db_query).
	discoverOnly := must(connRepo.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: ptr("w"),
		Name:        "discover-only",
		Kind:        connectionsrepo.Mysql,
		Params:      json.RawMessage(`{"host":"127.0.0.1"}`),
		CreatedBy:   "root",
	}))
	setPolicy(discoverOnly.ID, access.AccessPolicy{
		Kind:       access.Connection,
		ResourceID: discoverOnly.ID,
		Mode:       access.Enforced,
		Rules: []access.AccessRule{{
			ID:          "discover-alice-only",
			SubjectKind: access.SubjectUser,
			SubjectID:   "alice",
			Effect:      access.Allow,
			Operations:  []string{"discover"},
		}},
	})

	// 5. Root-created legacy connection scoped to workspace w2 where alice is NOT a member.
	otherWSLegacy := must(connRepo.Create(ctx, connectionsrepo.NewConnection{
		WorkspaceID: ptr("w2"),
		Name:        "other-ws-legacy",
		Kind:        connectionsrepo.Redis,
		Params:      json.RawMessage(`{"host":"127.0.0.1"}`),
		CreatedBy:   "root",
	}))
	setPolicy(otherWSLegacy.ID, access.AccessPolicy{
		Kind:       access.Connection,
		ResourceID: otherWSLegacy.ID,
		Mode:       access.Legacy,
		Rules:      []access.AccessRule{},
	})

	// Seed history for both alice and root on every connection.
	ok(t, histRepo.AddHistory(ctx, sharedLegacy.ID, "alice", "GET alice-legacy-key", true, 2, 1, nil))
	ok(t, histRepo.AddHistory(ctx, sharedLegacy.ID, "root", "GET root-legacy-secret", true, 3, 1, nil))
	ok(t, histRepo.AddHistory(ctx, delegatedEnforced.ID, "alice", "SELECT 'alice-delegated'", true, 4, 1, nil))
	ok(t, histRepo.AddHistory(ctx, delegatedEnforced.ID, "root", "SELECT 'root-delegated-secret'", true, 5, 1, nil))
	ok(t, histRepo.AddHistory(ctx, privateEnforced.ID, "alice", "SELECT 'alice-private-revoked'", true, 6, 1, nil))
	ok(t, histRepo.AddHistory(ctx, privateEnforced.ID, "root", "SELECT 'root-private-secret'", true, 7, 1, nil))
	ok(t, histRepo.AddHistory(ctx, discoverOnly.ID, "alice", "SELECT 'alice-discover-only'", true, 8, 1, nil))
	ok(t, histRepo.AddHistory(ctx, discoverOnly.ID, "root", "SELECT 'root-discover-only'", true, 9, 1, nil))
	ok(t, histRepo.AddHistory(ctx, otherWSLegacy.ID, "alice", "GET alice-other-ws", true, 10, 1, nil))
	ok(t, histRepo.AddHistory(ctx, otherWSLegacy.ID, "root", "GET root-other-ws", true, 11, 1, nil))

	// Non-root member querying workspace w sees own entries on accessible root-created connections only.
	resp := call("alice", "GET", "/db/history?workspace_id=w&limit=100", "")
	if resp.Code != 200 {
		t.Fatalf("alice workspace w status=%d body=%s", resp.Code, resp.Body.String())
	}
	var aliceBody allHistoryResponse
	ok(t, json.Unmarshal(resp.Body.Bytes(), &aliceBody))
	if aliceBody.Skipped != 2 {
		t.Fatalf("expected skipped=2 (privateEnforced + discoverOnly), got %d (%+v)", aliceBody.Skipped, aliceBody)
	}
	gotConns := make(map[string]string, len(aliceBody.Connections))
	for i := range aliceBody.Connections {
		gotConns[aliceBody.Connections[i].ID] = aliceBody.Connections[i].Name
	}
	if len(gotConns) != 2 || gotConns[sharedLegacy.ID] != "shared-legacy" || gotConns[delegatedEnforced.ID] != "delegated-enforced" {
		t.Fatalf("unexpected authorized connections for alice: %+v", aliceBody.Connections)
	}
	if _, leaked := gotConns[privateEnforced.ID]; leaked {
		t.Fatalf("privateEnforced leaked in alice connections: %+v", aliceBody.Connections)
	}
	if _, leaked := gotConns[discoverOnly.ID]; leaked {
		t.Fatalf("discoverOnly leaked in alice connections: %+v", aliceBody.Connections)
	}
	if _, leaked := gotConns[otherWSLegacy.ID]; leaked {
		t.Fatalf("otherWSLegacy leaked in alice connections: %+v", aliceBody.Connections)
	}

	wantAliceItems := map[string]string{
		"GET alice-legacy-key":     "shared-legacy",
		"SELECT 'alice-delegated'": "delegated-enforced",
	}
	if len(aliceBody.Items) != len(wantAliceItems) {
		t.Fatalf("expected %d items for alice, got %d: %+v", len(wantAliceItems), len(aliceBody.Items), aliceBody.Items)
	}
	for i := range aliceBody.Items {
		item := aliceBody.Items[i]
		if item.UserID == nil || *item.UserID != "alice" {
			t.Fatalf("non-alice history entry leaked: %+v", item)
		}
		wantConnName, expected := wantAliceItems[item.Statement]
		if !expected || item.ConnName != wantConnName {
			t.Fatalf("unexpected item for alice: %+v", item)
		}
		delete(wantAliceItems, item.Statement)
	}
	if len(wantAliceItems) != 0 {
		t.Fatalf("missing expected alice history entries: %+v", wantAliceItems)
	}

	// Querying workspace w2 (where alice is not a member) must skip w2-scoped connections.
	respW2 := call("alice", "GET", "/db/history?workspace_id=w2&limit=100", "")
	if respW2.Code != 200 {
		t.Fatalf("alice workspace w2 status=%d body=%s", respW2.Code, respW2.Body.String())
	}
	var aliceW2 allHistoryResponse
	ok(t, json.Unmarshal(respW2.Body.Bytes(), &aliceW2))
	if aliceW2.Skipped != 1 {
		t.Fatalf("expected skipped=1 (otherWSLegacy), got %d (%+v)", aliceW2.Skipped, aliceW2)
	}
	if len(aliceW2.Connections) != 1 || aliceW2.Connections[0].ID != sharedLegacy.ID {
		t.Fatalf("expected only global sharedLegacy for alice on w2, got %+v", aliceW2.Connections)
	}
	if len(aliceW2.Items) != 1 || aliceW2.Items[0].Statement != "GET alice-legacy-key" {
		t.Fatalf("unexpected w2 items for alice: %+v", aliceW2.Items)
	}

	// Root querying workspace w still sees all 4 workspace/global connections and all 8 entries.
	respRoot := call("root", "GET", "/db/history?workspace_id=w&limit=100", "")
	if respRoot.Code != 200 {
		t.Fatalf("root workspace w status=%d body=%s", respRoot.Code, respRoot.Body.String())
	}
	var rootBody allHistoryResponse
	ok(t, json.Unmarshal(respRoot.Body.Bytes(), &rootBody))
	if rootBody.Skipped != 0 || len(rootBody.Connections) != 4 || len(rootBody.Items) != 8 {
		t.Fatalf("unexpected root workspace w history: skipped=%d conns=%d items=%d", rootBody.Skipped, len(rootBody.Connections), len(rootBody.Items))
	}
}
