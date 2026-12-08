package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies ad-hoc response body parking + GET/HEAD .../responses/{id}/raw download permissions
// (owner succeeds, viewer 403, second editor 404, foreign workspace 404) and confirms saved execute never parks bodies.
func TestIntegratedAPIClientResponseDownloadParkingAndPermissionsProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, ownerToken := seedAccount(t, f, "api-dl-owner", true)
	ws1, err := workspaces.New(f.store).Create(context.Background(), "DL WS1", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	ws2, err := workspaces.New(f.store).Create(context.Background(), "DL WS2", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws1.ID); err != nil {
		t.Fatal(err)
	}
	viewer, viewerToken := seedAccount(t, f, "api-dl-viewer", false)
	if err = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	if err = workspaces.New(f.store).SetMember(context.Background(), ws1.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	editor2, editor2Token := seedAccount(t, f, "api-dl-editor2", false)
	if err = f.app.grants.SetGrants(context.Background(), editor2.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	if err = workspaces.New(f.store).SetMember(context.Background(), ws1.ID, editor2.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}

	payload := []byte{0x00, 0x01, 0xff, 0xfe, 'O', 'T', 'T', 'O', 0x80, 0x99}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
	}))
	defer peer.Close()

	base1 := "/api/v1/workspaces/" + ws1.ID + "/api-client/"
	base2 := "/api/v1/workspaces/" + ws2.ID + "/api-client/"

	// 1. Ad-hoc execute on non-UTF8 binary parks download body and returns body_id.
	execRaw, _ := json.Marshal(map[string]any{"method": "GET", "url": peer.URL + "/bin"})
	recExec := call(t, f.app.handler, "POST", base1+"execute", string(execRaw), ownerToken, nil)
	status(t, recExec, 200)
	var resp apiclient.Response
	if err = json.Unmarshal(recExec.Body.Bytes(), &resp); err != nil || resp.BodyID == nil || *resp.BodyID == "" {
		t.Fatalf("expected parked body_id for binary ad-hoc response: resp=%+v err=%v", resp, err)
	}
	dlPath := base1 + "responses/" + *resp.BodyID + "/raw"

	// 2. Owner GET and HEAD download raw bytes with attachment disposition.
	recDL := call(t, f.app.handler, "GET", dlPath, "", ownerToken, nil)
	status(t, recDL, 200)
	if !bytes.Equal(recDL.Body.Bytes(), payload) || recDL.Header().Get("Content-Disposition") != "attachment" || recDL.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("unexpected raw download: len=%d ct=%q cd=%q", recDL.Body.Len(), recDL.Header().Get("Content-Type"), recDL.Header().Get("Content-Disposition"))
	}
	recHead := call(t, f.app.handler, "HEAD", dlPath, "", ownerToken, nil)
	status(t, recHead, 200)
	if recHead.Body.Len() != 0 {
		t.Fatalf("HEAD raw download returned body bytes: %d", recHead.Body.Len())
	}

	// 3. Permission & isolation checks: unauth 401, viewer 403, second editor 404, foreign workspace 404.
	status(t, call(t, f.app.handler, "GET", dlPath, "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", dlPath, "", viewerToken, nil), 403)
	status(t, call(t, f.app.handler, "GET", dlPath, "", editor2Token, nil), 404)
	status(t, call(t, f.app.handler, "GET", base2+"responses/"+*resp.BodyID+"/raw", "", ownerToken, nil), 404)

	// 4. Saved execute on the same binary endpoint never parks a download body.
	saveRaw, _ := json.Marshal(map[string]any{"name": "Saved Binary", "method": "GET", "url": peer.URL + "/bin"})
	recSave := call(t, f.app.handler, "POST", base1+"requests", string(saveRaw), ownerToken, nil)
	status(t, recSave, 200)
	var saved apiclient.Request
	if err = json.Unmarshal(recSave.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	recSavedExec := call(t, f.app.handler, "POST", base1+"requests/"+saved.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recSavedExec, 200)
	var savedOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recSavedExec.Body.Bytes(), &savedOut); err != nil || savedOut.Response.BodyID != nil {
		t.Fatalf("saved execute should never park body_id: %+v err=%v", savedOut.Response, err)
	}
}
