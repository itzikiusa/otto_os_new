package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Mounted normal proof for saved form/multipart bodies, basic/bearer/api_key auth,
// and credentialed cross-host redirect stop through the single apiClientRuntime Executor.
func TestIntegratedAPIClientSavedAuthBodyAndCredentialRedirectProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, ownerToken := seedAccount(t, f, "api-auth-body-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Saved Auth/Body fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	const basicPass = "synthetic-basic-pass-41"
	const bearerTok = "synthetic-bearer-tok-52"
	const apiKeyVal = "synthetic-apikey-val-63"

	var foreignHits atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHits.Add(1)
		_, _ = io.WriteString(w, "leaked")
	}))
	defer foreign.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/form-basic":
			u, p, ok := r.BasicAuth()
			if !ok || u != "svc-user" || p != basicPass {
				t.Errorf("unexpected basic auth: ok=%v u=%q", ok, u)
			}
			if err := r.ParseForm(); err != nil || r.FormValue("item") != "a&b" {
				t.Errorf("unexpected form body: err=%v form=%v", err, r.Form)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"form":"ok","echo":"`+basicPass+`"}`)
		case "/multipart-bearer":
			if r.Header.Get("Authorization") != "Bearer "+bearerTok {
				t.Errorf("missing bearer auth: %q", r.Header.Get("Authorization"))
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("multipart parse failed: %v", err)
				w.WriteHeader(400)
				return
			}
			fh, hdr, err := r.FormFile("doc")
			if err != nil {
				t.Errorf("missing multipart file: %v", err)
				w.WriteHeader(400)
				return
			}
			defer fh.Close()
			raw, _ := io.ReadAll(fh)
			if r.FormValue("note") != "hello" || hdr.Filename != "note.txt" || string(raw) != "file-bytes" {
				t.Errorf("unexpected multipart content: note=%q file=%q raw=%q", r.FormValue("note"), hdr.Filename, string(raw))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"multipart":"ok","echo":"`+bearerTok+`"}`)
		case "/apikey-cross":
			if r.Header.Get("X-Service-Key") != apiKeyVal {
				t.Errorf("missing X-Service-Key on origin")
			}
			http.Redirect(w, r, foreign.URL+"/steal", http.StatusFound)
		case "/apikey-query-hop":
			if r.URL.Query().Get("api_key") != apiKeyVal {
				t.Errorf("missing query api_key on hop")
			}
			http.Redirect(w, r, "/apikey-query-done", http.StatusFound)
		case "/apikey-query-done":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"query_auth":"ok"}`)
		}
	}))
	defer origin.Close()

	save := func(payload map[string]any) apiclient.Request {
		raw, _ := json.Marshal(payload)
		rec := call(t, f.app.handler, "POST", base+"requests", string(raw), ownerToken, nil)
		status(t, rec, 200)
		var req apiclient.Request
		if err := json.Unmarshal(rec.Body.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		return req
	}

	formReq := save(map[string]any{
		"name":      "Saved Form Basic",
		"method":    "POST",
		"url":       origin.URL + "/form-basic",
		"body_mode": "form",
		"body":      "item=a%26b",
		"auth":      map[string]any{"type": "basic", "username": "svc-user", "password": basicPass},
	})
	multipartFields, _ := json.Marshal([]map[string]any{
		{"key": "note", "type": "text", "value": "hello"},
		{"key": "doc", "type": "file", "filename": "note.txt", "value": base64.StdEncoding.EncodeToString([]byte("file-bytes"))},
	})
	mpReq := save(map[string]any{
		"name":      "Saved Multipart Bearer",
		"method":    "POST",
		"url":       origin.URL + "/multipart-bearer",
		"body_mode": "multipart",
		"body":      string(multipartFields),
		"auth":      map[string]any{"type": "bearer", "token": bearerTok},
	})
	apiKeyCrossReq := save(map[string]any{
		"name":   "Saved APIKey Cross Redirect",
		"method": "GET",
		"url":    origin.URL + "/apikey-cross",
		"auth":   map[string]any{"type": "api_key", "in": "header", "key": "X-Service-Key", "value": apiKeyVal},
	})
	apiKeyQueryReq := save(map[string]any{
		"name":   "Saved APIKey Query Same-Origin",
		"method": "GET",
		"url":    origin.URL + "/apikey-query-hop",
		"auth":   map[string]any{"type": "api_key", "in": "query", "key": "api_key", "value": apiKeyVal},
	})

	// 1. Saved form + basic auth scrubs password.
	recForm := call(t, f.app.handler, "POST", base+"requests/"+formReq.ID+"/execute", `{"confirm":true}`, ownerToken, nil)
	status(t, recForm, 200)
	if strings.Contains(recForm.Body.String(), basicPass) {
		t.Fatalf("basic password leaked in response")
	}
	var formOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recForm.Body.Bytes(), &formOut); err != nil {
		t.Fatal(err)
	}
	if formOut.Response.Status != 200 || !strings.Contains(formOut.Response.Body, `"form":"ok"`) || !strings.Contains(formOut.Response.Body, apiclient.SecretMask) {
		t.Fatalf("unexpected form/basic response: %+v", formOut.Response)
	}

	// 2. Saved multipart + bearer auth scrubs token.
	recMP := call(t, f.app.handler, "POST", base+"requests/"+mpReq.ID+"/execute", `{"confirm":true}`, ownerToken, nil)
	status(t, recMP, 200)
	if strings.Contains(recMP.Body.String(), bearerTok) {
		t.Fatalf("bearer token leaked in response")
	}
	var mpOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recMP.Body.Bytes(), &mpOut); err != nil {
		t.Fatal(err)
	}
	if mpOut.Response.Status != 200 || !strings.Contains(mpOut.Response.Body, `"multipart":"ok"`) || !strings.Contains(mpOut.Response.Body, apiclient.SecretMask) {
		t.Fatalf("unexpected multipart/bearer response: %+v", mpOut.Response)
	}

	// 3. Saved api_key header stops cross-host redirect at 302 with trace note and 0 foreign hits.
	recCross := call(t, f.app.handler, "POST", base+"requests/"+apiKeyCrossReq.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recCross, 200)
	if strings.Contains(recCross.Body.String(), apiKeyVal) || foreignHits.Load() != 0 {
		t.Fatalf("api_key leaked or cross-host redirect followed: hits=%d", foreignHits.Load())
	}
	var crossOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recCross.Body.Bytes(), &crossOut); err != nil {
		t.Fatal(err)
	}
	if crossOut.Response.Status != 302 {
		t.Fatalf("expected stopped 302, got %d", crossOut.Response.Status)
	}
	foundStop := false
	for _, step := range crossOut.Response.Trace {
		if step.Label == "Redirect not followed" && strings.Contains(step.Detail, "carries credentials") {
			foundStop = true
		}
	}
	if !foundStop {
		t.Fatalf("missing Redirect not followed trace step: %+v", crossOut.Response.Trace)
	}

	// 4. Saved api_key query auth follows same-origin redirect cleanly.
	recQuery := call(t, f.app.handler, "POST", base+"requests/"+apiKeyQueryReq.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recQuery, 200)
	var queryOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recQuery.Body.Bytes(), &queryOut); err != nil {
		t.Fatal(err)
	}
	if queryOut.Response.Status != 200 || queryOut.Response.Body != `{"query_auth":"ok"}` {
		t.Fatalf("unexpected query api_key response: %+v", queryOut.Response)
	}
}
