package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedConnectorsAccessCapabilitiesBatchMountProof(t *testing.T) {
	t.Parallel()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "acc-root", true)
	viewer, viewerToken := seedAccount(t, f, "acc-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{
		{Feature: access.Connections, Capability: access.View},
		{Feature: access.Database, Capability: access.View},
	}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Connectors Access Batch", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	saveConn := func(name string) connectionsrepo.Connection {
		body := fmt.Sprintf(`{"name":%q,"kind":"redis","params":{"host":"127.0.0.1","port":6379},"read_only":true}`, name)
		w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", body, rootToken, nil)
		status(t, w, 200)
		var c connectionsrepo.Connection
		if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	cVisible := saveConn("Visible Redis")
	cHidden := saveConn("Hidden Redis")

	// Grant viewer discover+db_query on cVisible only; cHidden remains owner-only Enforced.
	polRepo := access.NewResourceAccessRepo(f.store)
	pol, err := polRepo.GetPolicy(ctx, access.Connection, cVisible.ID)
	if err != nil {
		t.Fatal(err)
	}
	pol.Rules = append(pol.Rules, access.AccessRule{
		ID:          "allow-viewer-discover",
		SubjectKind: access.SubjectUser,
		SubjectID:   viewer.ID,
		Effect:      access.Allow,
		Operations:  []string{"discover", "db_query"},
	})
	if _, err := polRepo.PutPolicy(ctx, pol, pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}

	batchPath := "/api/v1/access/connection/capabilities/batch"
	reqBody, _ := json.Marshal(map[string][]string{"ids": {cVisible.ID, cHidden.ID, "missing-id"}})

	// Anonymous denied 401; wrong method gets 405 Allow: POST.
	status(t, call(t, handler, "POST", batchPath, string(reqBody), "", nil), 401)
	w := call(t, handler, "GET", batchPath, "", rootToken, nil)
	status(t, w, 405)

	// Root receives EffectiveAccess for both saved connections and null for missing-id, in input order.
	w = call(t, handler, "POST", batchPath, string(reqBody), rootToken, nil)
	status(t, w, 200)
	type batchEntry struct {
		Kind       string `json:"kind"`
		ResourceID string `json:"resource_id"`
		Operations map[string]struct {
			Allowed        bool     `json:"allowed"`
			MatchedRuleIDs []string `json:"matched_rule_ids"`
		} `json:"operations"`
	}
	var rootResp []*batchEntry
	if err := json.Unmarshal(w.Body.Bytes(), &rootResp); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(rootResp) != 3 || rootResp[0] == nil || rootResp[0].ResourceID != cVisible.ID || rootResp[1] == nil || rootResp[1].ResourceID != cHidden.ID || rootResp[2] != nil {
		t.Fatalf("unexpected root capabilities batch order/entries: %s", w.Body.String())
	}
	if !rootResp[0].Operations["db_query"].Allowed || len(rootResp[0].Operations["db_query"].MatchedRuleIDs) != 0 {
		t.Fatalf("root capabilities batch must allow db_query and clear matched_rule_ids: %+v", rootResp[0])
	}

	// Viewer receives EffectiveAccess for cVisible and null for both cHidden (404/invisible) and missing-id.
	w = call(t, handler, "POST", batchPath, string(reqBody), viewerToken, nil)
	status(t, w, 200)
	var viewerResp []*batchEntry
	if err := json.Unmarshal(w.Body.Bytes(), &viewerResp); err != nil {
		t.Fatal(err, w.Body.String())
	}
	if len(viewerResp) != 3 || viewerResp[0] == nil || viewerResp[0].ResourceID != cVisible.ID || viewerResp[1] != nil || viewerResp[2] != nil {
		t.Fatalf("viewer capabilities batch leaked hidden resource or lost order: %s", w.Body.String())
	}
	if !viewerResp[0].Operations["db_query"].Allowed || viewerResp[0].Operations["configure"].Allowed {
		t.Fatalf("unexpected viewer operations on cVisible: %+v", viewerResp[0].Operations)
	}
}
