package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Reconciles normal saved execution entered via history snapshot vs loaded saved
// draft: history stores redacted "***" auth while reloading & running the linked
// saved request (request_id) resolves the real Keychain credential cleanly.
func TestIntegratedAPIClientHistoryEntryReplayVsLoadedSavedDraftReconciliationProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-hist-reconcile-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "History vs Draft WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	const realBearer = "saved-reconcile-bearer-60"
	var seenAuths []string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuths = append(seenAuths, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer peer.Close()

	// 1. Save request with Keychain bearer token and run once to create history.
	saveRaw, _ := json.Marshal(map[string]any{
		"name":   "Reconcile Auth Req",
		"method": "GET",
		"url":    peer.URL + "/items",
		"auth":   map[string]any{"type": "bearer", "token": realBearer},
	})
	recSave := call(t, f.app.handler, "POST", base+"requests", string(saveRaw), token, nil)
	status(t, recSave, 200)
	var saved apiclient.Request
	if err = json.Unmarshal(recSave.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	recRun1 := call(t, f.app.handler, "POST", base+"requests/"+saved.ID+"/execute", `{}`, token, nil)
	status(t, recRun1, 200)
	var run1 apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recRun1.Body.Bytes(), &run1); err != nil {
		t.Fatal(err)
	}

	// 2. Load history entry: verify request snapshot masks token as "***" and links request_id.
	recHist := call(t, f.app.handler, "GET", base+"history/"+run1.HistoryID, "", token, nil)
	status(t, recHist, 200)
	if strings.Contains(recHist.Body.String(), realBearer) {
		t.Fatalf("history entry leaked raw bearer secret: %s", recHist.Body.String())
	}
	var hist map[string]any
	if err = json.Unmarshal(recHist.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	reqSnap, _ := hist["request"].(map[string]any)
	snapAuth, _ := reqSnap["auth"].(map[string]any)
	if reqSnap["request_id"] != saved.ID || snapAuth["token"] != apiclient.SecretMask {
		t.Fatalf("history snapshot missing request_id or SecretMask: %+v", reqSnap)
	}

	// 3. Reconcile via loaded saved draft (GET requests/{request_id} -> ad-hoc /execute with saved opaque $secret ref):
	//    resolves real Keychain token cleanly without ever sending literal "***".
	recLoaded := call(t, f.app.handler, "GET", base+"requests/"+saved.ID, "", token, nil)
	status(t, recLoaded, 200)
	var loaded apiclient.Request
	if err = json.Unmarshal(recLoaded.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	reconcileExec, _ := json.Marshal(map[string]any{
		"method": loaded.Method,
		"url":    loaded.URL,
		"auth":   loaded.Auth,
	})
	status(t, call(t, f.app.handler, "POST", base+"execute", string(reconcileExec), token, nil), 200)

	if len(seenAuths) != 2 || seenAuths[0] != "Bearer "+realBearer || seenAuths[1] != "Bearer "+realBearer {
		t.Fatalf("reconciled saved draft execution did not deliver real bearer token: %+v", seenAuths)
	}
}
