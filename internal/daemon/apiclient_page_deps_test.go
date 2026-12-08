package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/apiclienthttp"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Short normal mounted proof for regular API Client page dependencies on the
// Go/Wails adoption overlay: scoped workspace selection, collection/request
// summary & detail reads, saved OpenAPI export, and execution history
// (summaries template/filters, detail, viewer read vs editor clear).
func TestIntegratedAPIClientPageDependenciesNormalProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, ownerToken := seedAccount(t, f, "api-page-owner", true)
	ws1, err := workspaces.New(f.store).Create(context.Background(), "API Page WS1", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := workspaces.New(f.store).Create(context.Background(), "API Page WS2", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Viewer has membership ONLY in ws1 (tests scoped workspace selection & cross-workspace denial).
	viewer, viewerToken := seedAccount(t, f, "api-page-viewer", false)
	if err = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	if err = workspaces.New(f.store).SetMember(context.Background(), ws1.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// 1. Scoped workspace selection & settings_patch.
	recWS := call(t, f.app.handler, "GET", "/api/v1/workspaces", "", viewerToken, nil)
	status(t, recWS, 200)
	if !strings.Contains(recWS.Body.String(), ws1.ID) || strings.Contains(recWS.Body.String(), ws2.ID) {
		t.Fatalf("workspace listing leaked unscoped workspace: %s", recWS.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch", "", ownerToken, nil), 200)
	status(t, call(t, f.app.handler, "PATCH", "/api/v1/workspaces/"+ws1.ID, `{"settings_patch":{"api_client":{"allow_local":true}}}`, ownerToken, nil), 200)

	const secretVal = "synthetic-openapi-history-secret-42"
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"echo":"`+secretVal+`"}`)
	}))
	defer peer.Close()

	base1 := "/api/v1/workspaces/" + ws1.ID + "/api-client/"
	base2 := "/api/v1/workspaces/" + ws2.ID + "/api-client/"

	// Seed one collection + one saved request (with secret auth + docs_md) in ws1.
	recCol := call(t, f.app.handler, "POST", base1+"collections", `{"name":"Orders API"}`, ownerToken, nil)
	status(t, recCol, 200)
	var col apiclient.Collection
	if err = json.Unmarshal(recCol.Body.Bytes(), &col); err != nil || col.ID == "" {
		t.Fatal(err, recCol.Body.String())
	}
	reqPayload, _ := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "List Orders",
		"method":        "GET",
		"url":           peer.URL + "/orders",
		"auth":          map[string]any{"type": "bearer", "token": secretVal},
		"extras":        map[string]any{"docs_md": "Returns orders", "settings": map[string]any{"follow_redirects": false}},
	})
	recReq := call(t, f.app.handler, "POST", base1+"requests", string(reqPayload), ownerToken, nil)
	status(t, recReq, 200)
	var saved apiclient.Request
	if err = json.Unmarshal(recReq.Body.Bytes(), &saved); err != nil || saved.ID == "" {
		t.Fatal(err, recReq.Body.String())
	}

	// Regular page tree reads: Viewer reads ws1 collections/summaries/detail, denied on ws2.
	status(t, call(t, f.app.handler, "GET", base1+"collections", "", viewerToken, nil), 200)
	recSums := call(t, f.app.handler, "GET", base1+"requests/summaries", "", viewerToken, nil)
	status(t, recSums, 200)
	if !strings.Contains(recSums.Body.String(), saved.ID) {
		t.Fatalf("requests/summaries missing saved request: %s", recSums.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", base1+"requests/"+saved.ID, "", viewerToken, nil), 200)
	status(t, call(t, f.app.handler, "GET", base2+"collections", "", viewerToken, nil), 403)

	// 2. Saved OpenAPI export (secret-free, workspace-scoped, Viewer-readable).
	recOAPI := call(t, f.app.handler, "GET", base1+"collections/"+col.ID+"/openapi", "", viewerToken, nil)
	status(t, recOAPI, 200)
	if strings.Contains(recOAPI.Body.String(), secretVal) || strings.Contains(recOAPI.Body.String(), "$secret") {
		t.Fatalf("OpenAPI export disclosed secret or marker: %s", recOAPI.Body.String())
	}
	if !strings.Contains(recOAPI.Body.String(), `"openapi":"3.0.3"`) || !strings.Contains(recOAPI.Body.String(), `"/orders"`) || !strings.Contains(recOAPI.Body.String(), `"Returns orders"`) {
		t.Fatalf("OpenAPI export missing expected operation metadata: %s", recOAPI.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", base2+"collections/"+col.ID+"/openapi", "", ownerToken, nil), 404)

	// 3. Execution history: static route template, summaries filter, detail replay, viewer vs owner clear.
	if got := apiclienthttp.MatchedTemplate(base1 + "history/summaries"); got != "/api/v1/workspaces/{wid}/api-client/history/summaries" {
		t.Fatalf("history/summaries template mismatch: %q", got)
	}
	recExec := call(t, f.app.handler, "POST", base1+"requests/"+saved.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recExec, 200)
	var execOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recExec.Body.Bytes(), &execOut); err != nil || execOut.HistoryID == "" {
		t.Fatal(err, recExec.Body.String())
	}
	recHistSums := call(t, f.app.handler, "GET", base1+"history/summaries?q=orders&status=200&request_id="+saved.ID, "", viewerToken, nil)
	status(t, recHistSums, 200)
	if !strings.Contains(recHistSums.Body.String(), execOut.HistoryID) || !strings.Contains(recHistSums.Body.String(), `"kind":"human"`) {
		t.Fatalf("history/summaries missing executed row: %s", recHistSums.Body.String())
	}
	recHistDetail := call(t, f.app.handler, "GET", base1+"history/"+execOut.HistoryID, "", viewerToken, nil)
	status(t, recHistDetail, 200)
	if strings.Contains(recHistDetail.Body.String(), secretVal) {
		t.Fatalf("history detail disclosed secret")
	}
	status(t, call(t, f.app.handler, "DELETE", base1+"history", "", viewerToken, nil), 403)
	status(t, call(t, f.app.handler, "DELETE", base1+"history", "", ownerToken, nil), 204)
	recAfterClear := call(t, f.app.handler, "GET", base1+"history/summaries", "", ownerToken, nil)
	status(t, recAfterClear, 200)
	if strings.TrimSpace(recAfterClear.Body.String()) != "[]" {
		t.Fatalf("history not cleared: %s", recAfterClear.Body.String())
	}
}
