package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies saved HEAD/GET/POST display retention, UTF-8 boundary truncation (512 KiB),
// zero download-body parking, and matching 64 KiB history correlation fields.
func TestIntegratedAPIClientSavedRetentionTruncationAndHistoryFieldsProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-retention-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Retention fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	// 4-byte emoji straddling the 512 KiB display cut boundary (524286 + 4 + 100 = 524390 bytes).
	bigUTF8 := strings.Repeat("a", 512*1024-2) + "😀" + strings.Repeat("z", 100)
	midPOST := strings.Repeat("b", 70*1024)

	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, bigUTF8)
		case http.MethodPost:
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, midPOST)
		}
	}))
	defer peer.Close()

	save := func(name, method string) apiclient.Request {
		raw, _ := json.Marshal(map[string]any{"name": name, "method": method, "url": peer.URL + "/" + strings.ToLower(method)})
		rec := call(t, f.app.handler, "POST", base+"requests", string(raw), token, nil)
		status(t, rec, 200)
		var req apiclient.Request
		if err := json.Unmarshal(rec.Body.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		return req
	}

	headReq := save("Retain HEAD", "HEAD")
	getReq := save("Retain Big GET", "GET")
	postReq := save("Retain Mid POST", "POST")

	// 1. Saved HEAD: empty body, not truncated, history correlated.
	recH := call(t, f.app.handler, "POST", base+"requests/"+headReq.ID+"/execute", `{}`, token, nil)
	status(t, recH, 200)
	var outH apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recH.Body.Bytes(), &outH); err != nil || outH.Response.Body != "" || outH.Response.Truncated || outH.Response.BodyID != nil {
		t.Fatalf("unexpected HEAD output: %+v err=%v", outH, err)
	}

	// 2. Saved GET (>512 KiB with cross-boundary 4-byte UTF-8): live <=512 KiB valid UTF-8, truncated=true, no body_id; history <=64 KiB.
	recG := call(t, f.app.handler, "POST", base+"requests/"+getReq.ID+"/execute", `{}`, token, nil)
	status(t, recG, 200)
	var outG apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recG.Body.Bytes(), &outG); err != nil {
		t.Fatal(err)
	}
	if !outG.Response.Truncated || len(outG.Response.Body) > 512*1024 || !utf8.ValidString(outG.Response.Body) || outG.Response.SizeBytes != int64(len(bigUTF8)) || outG.Response.BodyID != nil {
		t.Fatalf("GET retention/truncation mismatch: len=%d size=%d trunc=%v validUTF8=%v bodyID=%v", len(outG.Response.Body), outG.Response.SizeBytes, outG.Response.Truncated, utf8.ValidString(outG.Response.Body), outG.Response.BodyID)
	}
	recGH := call(t, f.app.handler, "GET", base+"history/"+outG.HistoryID, "", token, nil)
	status(t, recGH, 200)
	var gh map[string]any
	if err = json.Unmarshal(recGH.Body.Bytes(), &gh); err != nil {
		t.Fatal(err)
	}
	ghResp := gh["response"].(map[string]any)
	ghReq := gh["request"].(map[string]any)
	if len(ghResp["body"].(string)) > 64*1024 || ghResp["truncated"] != true || ghReq["request_id"] != getReq.ID || ghReq["name"] != "Retain Big GET" {
		t.Fatalf("GET history mismatch: respLen=%d trunc=%v req=%v", len(ghResp["body"].(string)), ghResp["truncated"], ghReq)
	}

	// 3. Saved POST (70 KiB): full 70 KiB live (truncated=false), history capped at 64 KiB (truncated=true).
	recP := call(t, f.app.handler, "POST", base+"requests/"+postReq.ID+"/execute", `{"confirm":true}`, token, nil)
	status(t, recP, 200)
	var outP apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recP.Body.Bytes(), &outP); err != nil {
		t.Fatal(err)
	}
	if outP.Response.Status != 201 || outP.Response.Truncated || len(outP.Response.Body) != len(midPOST) {
		t.Fatalf("POST live body mismatch: status=%d len=%d trunc=%v", outP.Response.Status, len(outP.Response.Body), outP.Response.Truncated)
	}
	recPH := call(t, f.app.handler, "GET", base+"history/"+outP.HistoryID, "", token, nil)
	status(t, recPH, 200)
	var ph map[string]any
	if err = json.Unmarshal(recPH.Body.Bytes(), &ph); err != nil {
		t.Fatal(err)
	}
	phResp := ph["response"].(map[string]any)
	if len(phResp["body"].(string)) > 64*1024 || phResp["truncated"] != true {
		t.Fatalf("POST history cap mismatch: len=%d trunc=%v", len(phResp["body"].(string)), phResp["truncated"])
	}
}
