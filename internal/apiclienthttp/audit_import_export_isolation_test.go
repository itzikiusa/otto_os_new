package apiclienthttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type teamHTTPFixture struct {
	handler http.Handler
	store   *state.Store
	secrets *fixtureSecrets
}

func setupTeamHTTP(t *testing.T) *teamHTTPFixture {
	t.Helper()
	ctx := context.Background()
	s, err := state.Open(ctx, filepath.Join(t.TempDir(), "team-fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	err = s.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, u := range []struct {
			id   string
			root int
		}{{"editor-a", 0}, {"editor-b", 0}, {"viewer", 0}} {
			if _, e := tx.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?,'x',?,?,'2026-01-01T00:00:00Z')`, u.id, u.id, u.id, u.root); e != nil {
				return e
			}
		}
		for _, wid := range []string{"w1", "w2"} {
			if _, e := tx.Exec(`INSERT INTO workspaces(id,name,root_path,created_at,settings_json) VALUES(?,?,?,'2026-01-01T00:00:00Z','{"api_client":{"allow_local":true}}')`, wid, wid, "/synthetic"); e != nil {
				return e
			}
		}
		for _, m := range []struct{ wid, uid, role string }{
			{"w1", "editor-a", "editor"},
			{"w1", "editor-b", "editor"},
			{"w1", "viewer", "viewer"},
			{"w2", "editor-a", "editor"},
		} {
			if _, e := tx.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,?)`, m.wid, m.uid, m.role); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(events.DefaultCapacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	vault := &fixtureSecrets{values: map[string]string{}}
	h, err := New(Options{
		Events:  bus,
		Store:   s,
		Secrets: vault,
		Policy:  fixturePolicy{roles: access.NewRoleChecker(s)},
		Resolve: func(r *http.Request) (auth.Context, error) {
			switch r.Header.Get("Authorization") {
			case "Bearer root":
				return auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}, nil
			case "Bearer editor-a":
				return auth.Context{EffectiveUser: identity.User{ID: "editor-a"}}, nil
			case "Bearer editor-b":
				return auth.Context{EffectiveUser: identity.User{ID: "editor-b"}}, nil
			case "Bearer viewer":
				return auth.Context{EffectiveUser: identity.User{ID: "viewer"}}, nil
			}
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.(*handler).executor.Close() })
	return &teamHTTPFixture{handler: h, store: s, secrets: vault}
}

func TestHTTPOpenAPIExportAndListPreserveSecretRefsWithoutLeaking(t *testing.T) {
	f := setupTeamHTTP(t)
	base := "/api/v1/workspaces/w1/api-client/"
	const (
		bearerSecret = "syn-audit-bearer-06"
		apiKeySecret = "syn-audit-apikey-06"
		headerSecret = "syn-audit-hdr-secret-06"
		scriptSecret = "syn-audit-script-secret-06"
	)

	wCol := call(f.handler, "POST", base+"collections", "editor-a", `{"name":"Billing API"}`)
	if wCol.Code != 200 {
		t.Fatalf("create collection: %d %s", wCol.Code, wCol.Body.String())
	}
	colID := bodyObject(t, wCol)["id"].(string)

	r1Payload, _ := json.Marshal(map[string]any{
		"collection_id": colID,
		"name":          "Get Invoice",
		"method":        "GET",
		"url":           "https://billing.example/v1/invoices",
		"headers": []map[string]any{
			{"key": "X-Api-Key", "value": headerSecret, "enabled": true},
			{"key": "X-Trace", "value": "trace-safe", "enabled": true},
		},
		"auth":   map[string]any{"type": "bearer", "token": bearerSecret},
		"extras": map[string]any{"docs_md": "Invoice docs", "scripts": map[string]any{"pre": scriptSecret}},
	})
	w1 := call(f.handler, "POST", base+"requests", "editor-a", string(r1Payload))
	if w1.Code != 200 || strings.Contains(w1.Body.String(), bearerSecret) {
		t.Fatalf("save r1 failed or leaked secret: %d %s", w1.Code, w1.Body.String())
	}
	r1ID := bodyObject(t, w1)["id"].(string)

	r2Payload, _ := json.Marshal(map[string]any{
		"collection_id": colID,
		"name":          "Create Refund",
		"method":        "POST",
		"url":           "https://billing.example/v1/refunds",
		"body_mode":     "json",
		"body":          `{"amount":100}`,
		"auth":          map[string]any{"type": "api_key", "in": "header", "key": "X-Billing-Key", "value": apiKeySecret},
	})
	w2 := call(f.handler, "POST", base+"requests", "editor-a", string(r2Payload))
	if w2.Code != 200 || strings.Contains(w2.Body.String(), apiKeySecret) {
		t.Fatalf("save r2 failed or leaked secret: %d %s", w2.Code, w2.Body.String())
	}
	r2ID := bodyObject(t, w2)["id"].(string)

	// Viewer can export OpenAPI; cross-workspace collection ID returns 404.
	wExport := call(f.handler, "GET", base+"collections/"+colID+"/openapi", "viewer", "")
	if wExport.Code != 200 {
		t.Fatalf("openapi export: %d %s", wExport.Code, wExport.Body.String())
	}
	exportText := wExport.Body.String()
	for _, forbidden := range []string{bearerSecret, apiKeySecret, headerSecret, scriptSecret, "$secret"} {
		if strings.Contains(exportText, forbidden) {
			t.Fatalf("OpenAPI export leaked %q: %s", forbidden, exportText)
		}
	}
	if !strings.Contains(exportText, "trace-safe") || !strings.Contains(exportText, "Invoice docs") {
		t.Fatalf("OpenAPI export dropped safe metadata: %s", exportText)
	}
	if wForeign := call(f.handler, "GET", "/api/v1/workspaces/w2/api-client/collections/"+colID+"/openapi", "editor-a", ""); wForeign.Code != 404 {
		t.Fatalf("cross-workspace OpenAPI export expected 404, got %d", wForeign.Code)
	}

	// Listing requests (Postman collection export source) returns $secret refs, never plaintext secrets.
	wList := call(f.handler, "GET", base+"requests?collection_id="+colID, "viewer", "")
	if wList.Code != 200 || strings.Contains(wList.Body.String(), bearerSecret) || strings.Contains(wList.Body.String(), apiKeySecret) {
		t.Fatalf("request list leaked plaintext secret: %d %s", wList.Code, wList.Body.String())
	}
	for _, id := range []string{r1ID, r2ID} {
		var authJSON string
		if err := f.store.Reader.QueryRow(`SELECT auth_json FROM api_requests WHERE id=?`, id).Scan(&authJSON); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(authJSON, apiclient.RequestSecretRef(id)) || strings.Contains(authJSON, bearerSecret) || strings.Contains(authJSON, apiKeySecret) {
			t.Fatalf("request %s auth_json corrupted or leaked: %s", id, authJSON)
		}
		if _, ok, _ := f.secrets.Get(apiclient.RequestSecretRef(id)); !ok {
			t.Fatalf("request %s secret blob missing after export", id)
		}
	}
}

func TestHTTPEnvironmentImportExportPreservesTypesSecretKeysAndMasksValues(t *testing.T) {
	f := setupTeamHTTP(t)
	baseW1 := "/api/v1/workspaces/w1/api-client/environments"
	baseW2 := "/api/v1/workspaces/w2/api-client/environments"
	const (
		secAlpha = "syn-env-alpha-18"
		secBeta  = "syn-env-beta-18"
	)
	origVars := map[string]any{
		"base_url": "https://service.local",
		"retries":  float64(3),
		"ratio":    1.25,
		"debug":    true,
		"tags":     []any{"canary", "eu"},
		"meta":     map[string]any{"region": "frankfurt", "tier": float64(2)},
	}
	createBody, _ := json.Marshal(map[string]any{
		"name":          "Staging",
		"variables":     origVars,
		"secret_keys":   []string{"API_KEY", "DB_PASS"},
		"secret_values": map[string]string{"API_KEY": secAlpha, "DB_PASS": secBeta},
	})
	if wDenied := call(f.handler, "POST", baseW1, "viewer", string(createBody)); wDenied.Code != 403 {
		t.Fatalf("viewer POST environment expected 403, got %d", wDenied.Code)
	}
	wCreate := call(f.handler, "POST", baseW1, "editor-a", string(createBody))
	if wCreate.Code != 200 || strings.Contains(wCreate.Body.String(), secAlpha) || strings.Contains(wCreate.Body.String(), secBeta) {
		t.Fatalf("create env failed or leaked secret: %d %s", wCreate.Code, wCreate.Body.String())
	}
	envID := bodyObject(t, wCreate)["id"].(string)

	// Viewer cannot mutate, activate, or delete environments, but can read non-secret export.
	for _, tc := range []struct{ method, path, body string }{
		{"PATCH", baseW1 + "/" + envID, `{"name":"Denied"}`},
		{"POST", baseW1 + "/" + envID + "/activate", ""},
		{"DELETE", baseW1 + "/" + envID, ""},
	} {
		if w := call(f.handler, tc.method, tc.path, "viewer", tc.body); w.Code != 403 {
			t.Fatalf("viewer %s %s expected 403, got %d", tc.method, tc.path, w.Code)
		}
	}
	wExport := call(f.handler, "GET", baseW1, "viewer", "")
	if wExport.Code != 200 || strings.Contains(wExport.Body.String(), secAlpha) || strings.Contains(wExport.Body.String(), secBeta) {
		t.Fatalf("env export failed or leaked secrets: %d %s", wExport.Code, wExport.Body.String())
	}
	var exported []map[string]any
	if err := json.Unmarshal(wExport.Body.Bytes(), &exported); err != nil || len(exported) != 1 {
		t.Fatalf("unexpected export: %v %s", err, wExport.Body.String())
	}
	exportedVars := exported[0]["variables"].(map[string]any)
	if !reflect.DeepEqual(exportedVars, origVars) {
		t.Fatalf("exported variable types mismatch: got=%#v want=%#v", exportedVars, origVars)
	}
	if !reflect.DeepEqual(exported[0]["secret_keys"], []any{"API_KEY", "DB_PASS"}) {
		t.Fatalf("exported secret_keys mismatch: %#v", exported[0]["secret_keys"])
	}

	// Round-trip import into w2 without carrying secret values.
	importBody, _ := json.Marshal(map[string]any{
		"name":        exported[0]["name"],
		"variables":   exportedVars,
		"secret_keys": exported[0]["secret_keys"],
	})
	wImport := call(f.handler, "POST", baseW2, "editor-a", string(importBody))
	if wImport.Code != 200 {
		t.Fatalf("import env into w2: %d %s", wImport.Code, wImport.Body.String())
	}
	imported := bodyObject(t, wImport)
	if !reflect.DeepEqual(imported["variables"], origVars) || !reflect.DeepEqual(imported["secret_keys"], []any{"API_KEY", "DB_PASS"}) {
		t.Fatalf("round-trip import mismatch: %#v", imported)
	}
	if rawBlob, ok, _ := f.secrets.Get(apiclient.EnvironmentSecretRef(imported["id"].(string))); ok && (strings.Contains(rawBlob, secAlpha) || strings.Contains(rawBlob, secBeta)) {
		t.Fatalf("imported environment inherited source workspace secrets")
	}
}

func TestHTTPActiveEnvironmentSwitchAndCrossUserCookieIsolation(t *testing.T) {
	f := setupTeamHTTP(t)
	baseW1 := "/api/v1/workspaces/w1/api-client/"
	baseW2 := "/api/v1/workspaces/w2/api-client/"
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"env":"`+r.Header.Get("X-Env")+`","sec":"`+r.Header.Get("X-Sec")+`","cookie":"`+r.Header.Get("Cookie")+`"}`)
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: r.URL.Query().Get("u"), Path: "/"})
			_, _ = io.WriteString(w, "ok")
		}
	}))
	defer peer.Close()

	const (
		secAlpha = "syn-switch-alpha-07"
		secBeta  = "syn-switch-beta-07"
	)
	mkEnv := func(name, tag, sec string) string {
		raw, _ := json.Marshal(map[string]any{
			"name":          name,
			"variables":     map[string]any{"ENV_TAG": tag},
			"secret_keys":   []string{"ENV_SEC"},
			"secret_values": map[string]string{"ENV_SEC": sec},
		})
		w := call(f.handler, "POST", baseW1+"environments", "editor-a", string(raw))
		if w.Code != 200 {
			t.Fatalf("create env %s: %d %s", name, w.Code, w.Body.String())
		}
		return bodyObject(t, w)["id"].(string)
	}
	envA := mkEnv("Alpha", "alpha", secAlpha)
	envB := mkEnv("Beta", "beta", secBeta)

	reqRaw, _ := json.Marshal(map[string]any{
		"name":   "Echo Env",
		"method": "GET",
		"url":    peer.URL + "/echo",
		"headers": []map[string]any{
			{"key": "X-Env", "value": "{{ENV_TAG}}", "enabled": true},
			{"key": "X-Sec", "value": "{{ENV_SEC}}", "enabled": true},
		},
	})
	wReq := call(f.handler, "POST", baseW1+"requests", "editor-a", string(reqRaw))
	if wReq.Code != 200 {
		t.Fatalf("create request: %d %s", wReq.Code, wReq.Body.String())
	}
	reqID := bodyObject(t, wReq)["id"].(string)

	// Switch Alpha -> Beta and confirm resolved env + secret scrubbing.
	for _, tc := range []struct{ id, tag, sec string }{{envA, "alpha", secAlpha}, {envB, "beta", secBeta}} {
		if w := call(f.handler, "POST", baseW1+"environments/"+tc.id+"/activate", "editor-a", ""); w.Code != 200 {
			t.Fatalf("activate %s: %d %s", tc.tag, w.Code, w.Body.String())
		}
		wRun := call(f.handler, "POST", baseW1+"requests/"+reqID+"/execute", "editor-a", `{}`)
		if wRun.Code != 200 || strings.Contains(wRun.Body.String(), tc.sec) {
			t.Fatalf("run %s failed or leaked secret: %d %s", tc.tag, wRun.Code, wRun.Body.String())
		}
		var resp apiclient.RunSavedRequestResp
		if err := json.Unmarshal(wRun.Body.Bytes(), &resp); err != nil || !strings.Contains(resp.Response.Body, `"env":"`+tc.tag+`","sec":"***"`) {
			t.Fatalf("unexpected active env %s response: %+v err=%v", tc.tag, resp.Response, err)
		}
	}

	// Viewer cannot list or clear cookies.
	for _, method := range []string{"GET", "HEAD", "DELETE"} {
		if w := call(f.handler, method, baseW1+"cookies", "viewer", ""); w.Code != 403 {
			t.Fatalf("viewer %s cookies expected 403, got %d", method, w.Code)
		}
	}

	// Seed isolated cookies for editor-a (w1), editor-b (w1), and editor-a (w2).
	for _, tc := range []struct{ base, token, val string }{
		{baseW1, "editor-a", "edA-w1"},
		{baseW1, "editor-b", "edB-w1"},
		{baseW2, "editor-a", "edA-w2"},
	} {
		w := call(f.handler, "POST", tc.base+"execute", tc.token, `{"method":"GET","url":"`+peer.URL+`/login?u=`+tc.val+`"}`)
		if w.Code != 200 {
			t.Fatalf("login %s: %d %s", tc.val, w.Code, w.Body.String())
		}
	}

	// Clear editor-a's cookies in w1 only.
	if w := call(f.handler, "DELETE", baseW1+"cookies", "editor-a", ""); w.Code != 204 {
		t.Fatalf("clear editor-a/w1 cookies: %d %s", w.Code, w.Body.String())
	}

	// editor-a in w1 has empty cookies; editor-b in w1 and editor-a in w2 remain untouched.
	for _, tc := range []struct {
		base, token, wantCookie string
		wantCount               int
	}{
		{baseW1, "editor-a", "", 0},
		{baseW1, "editor-b", "sid=edB-w1", 1},
		{baseW2, "editor-a", "sid=edA-w2", 1},
	} {
		wList := call(f.handler, "GET", tc.base+"cookies", tc.token, "")
		if wList.Code != 200 {
			t.Fatalf("list cookies %s %s: %d %s", tc.base, tc.token, wList.Code, wList.Body.String())
		}
		var rows []apiclient.CookieView
		if err := json.Unmarshal(wList.Body.Bytes(), &rows); err != nil || len(rows) != tc.wantCount {
			t.Fatalf("cookie list %s %s: got=%+v wantCount=%d err=%v", tc.base, tc.token, rows, tc.wantCount, err)
		}
		wEcho := call(f.handler, "POST", tc.base+"execute", tc.token, `{"method":"GET","url":"`+peer.URL+`/echo"}`)
		if wEcho.Code != 200 || !strings.Contains(bodyObject(t, wEcho)["body"].(string), `"cookie":"`+tc.wantCookie+`"`) {
			t.Fatalf("cookie wire check %s %s: code=%d body=%s want=%q", tc.base, tc.token, wEcho.Code, wEcho.Body.String(), tc.wantCookie)
		}
	}
}

func TestHTTPTeamEditorDuplicateMoveRunRBACAndSecretIntegrity(t *testing.T) {
	f := setupTeamHTTP(t)
	base := "/api/v1/workspaces/w1/api-client/"
	const origSecret = "syn-team-bearer-1119"
	var seenAuths []string
	var seenHeaders []string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuths = append(seenAuths, r.Header.Get("Authorization"))
		seenHeaders = append(seenHeaders, r.Header.Get("X-Team"))
		http.Redirect(w, r, "/followed", http.StatusFound)
	}))
	defer peer.Close()

	mkCol := func(name string) string {
		w := call(f.handler, "POST", base+"collections", "editor-a", `{"name":"`+name+`"}`)
		if w.Code != 200 {
			t.Fatalf("create collection %s: %d %s", name, w.Code, w.Body.String())
		}
		return bodyObject(t, w)["id"].(string)
	}
	colA := mkCol("Folder A")
	colB := mkCol("Folder B")

	origPayload, _ := json.Marshal(map[string]any{
		"collection_id": colA,
		"name":          "Team Redirect",
		"method":        "GET",
		"url":           peer.URL + "/check",
		"headers":       []map[string]any{{"key": "X-Team", "value": "platform", "enabled": true}},
		"auth":          map[string]any{"type": "bearer", "token": origSecret},
		"extras":        map[string]any{"settings": map[string]any{"follow_redirects": false, "timeout_ms": 4500}},
	})
	wOrig := call(f.handler, "POST", base+"requests", "editor-a", string(origPayload))
	if wOrig.Code != 200 || strings.Contains(wOrig.Body.String(), origSecret) {
		t.Fatalf("create orig: %d %s", wOrig.Code, wOrig.Body.String())
	}
	var orig apiclient.Request
	if err := json.Unmarshal(wOrig.Body.Bytes(), &orig); err != nil {
		t.Fatal(err)
	}

	// Viewer RBAC boundaries: can read, cannot create/move/delete/execute.
	if w := call(f.handler, "GET", base+"requests/"+orig.ID, "viewer", ""); w.Code != 200 {
		t.Fatalf("viewer GET request expected 200, got %d", w.Code)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", base + "requests", string(origPayload)},
		{"PATCH", base + "requests/" + orig.ID, `{"collection_id":"` + colB + `","name":"Denied","method":"GET","url":"` + orig.URL + `"}`},
		{"DELETE", base + "requests/" + orig.ID, ""},
		{"POST", base + "requests/" + orig.ID + "/execute", `{}`},
	} {
		if w := call(f.handler, tc.method, tc.path, "viewer", tc.body); w.Code != 403 {
			t.Fatalf("viewer %s %s expected 403, got %d", tc.method, tc.path, w.Code)
		}
	}

	// Editor moves orig colA -> colB omitting auth: preserves orig.ID, $secret ref, and extras.settings.
	moveRaw, _ := json.Marshal(map[string]any{
		"collection_id": colB,
		"name":          orig.Name,
		"method":        orig.Method,
		"url":           orig.URL,
		"headers":       orig.Headers,
		"query":         orig.Query,
		"body_mode":     orig.BodyMode,
		"body":          orig.Body,
		"extras":        orig.Extras,
	})
	wMove := call(f.handler, "PATCH", base+"requests/"+orig.ID, "editor-b", string(moveRaw))
	if wMove.Code != 200 {
		t.Fatalf("move request: %d %s", wMove.Code, wMove.Body.String())
	}
	var moved apiclient.Request
	if err := json.Unmarshal(wMove.Body.Bytes(), &moved); err != nil || moved.ID != orig.ID || moved.CollectionID == nil || *moved.CollectionID != colB {
		t.Fatalf("move lost ID/collection: orig=%s moved=%+v err=%v", orig.ID, moved, err)
	}
	if ref, ok := apiclient.MarkerRef(moved.Auth.(map[string]any)["token"]); !ok || ref != apiclient.RequestSecretRef(orig.ID) {
		t.Fatalf("move corrupted $secret ref: %#v", moved.Auth)
	}

	// Grafting orig's $secret ref into a new duplicate is rejected without corrupting orig.
	graftRaw, _ := json.Marshal(map[string]any{
		"collection_id": colA,
		"name":          orig.Name + " (graft)",
		"method":        moved.Method,
		"url":           moved.URL,
		"auth":          moved.Auth,
	})
	if wGraft := call(f.handler, "POST", base+"requests", "editor-b", string(graftRaw)); wGraft.Code != 400 {
		t.Fatalf("foreign secret graft expected 400, got %d %s", wGraft.Code, wGraft.Body.String())
	}

	// Ordinary duplicate blanks auth secret, preserves settings/headers, and creates a distinct ID.
	dupRaw, _ := json.Marshal(map[string]any{
		"collection_id": colA,
		"name":          orig.Name + " (copy)",
		"method":        moved.Method,
		"url":           moved.URL,
		"headers":       moved.Headers,
		"query":         moved.Query,
		"body_mode":     moved.BodyMode,
		"body":          moved.Body,
		"auth":          map[string]any{"type": "bearer", "token": ""},
		"extras":        moved.Extras,
	})
	wDup := call(f.handler, "POST", base+"requests", "editor-b", string(dupRaw))
	if wDup.Code != 200 {
		t.Fatalf("duplicate request: %d %s", wDup.Code, wDup.Body.String())
	}
	var dup apiclient.Request
	if err := json.Unmarshal(wDup.Body.Bytes(), &dup); err != nil || dup.ID == "" || dup.ID == orig.ID {
		t.Fatalf("duplicate ID invalid: orig=%s dup=%+v err=%v", orig.ID, dup, err)
	}

	// Running duplicate preserves follow_redirects=false (302), header, history linkage, and sends NO source secret.
	wDupRun := call(f.handler, "POST", base+"requests/"+dup.ID+"/execute", "editor-b", `{}`)
	if wDupRun.Code != 200 {
		t.Fatalf("run dup: %d %s", wDupRun.Code, wDupRun.Body.String())
	}
	var dupResp apiclient.RunSavedRequestResp
	if err := json.Unmarshal(wDupRun.Body.Bytes(), &dupResp); err != nil || dupResp.RequestID != dup.ID || dupResp.Response.Status != 302 || dupResp.HistoryID == "" {
		t.Fatalf("dup run lost settings or linkage: %+v err=%v", dupResp, err)
	}
	if len(seenAuths) != 1 || seenAuths[0] != "" || seenHeaders[0] != "platform" {
		t.Fatalf("dup run carried unexpected auth/headers: auths=%v headers=%v", seenAuths, seenHeaders)
	}
	wHist := call(f.handler, "GET", base+"history/"+dupResp.HistoryID, "viewer", "")
	if wHist.Code != 200 || bodyObject(t, wHist)["request"].(map[string]any)["request_id"] != dup.ID {
		t.Fatalf("history entry mismatch: %d %s", wHist.Code, wHist.Body.String())
	}

	// Original request still runs with its intact $secret ref and original secret.
	wOrigRun := call(f.handler, "POST", base+"requests/"+orig.ID+"/execute", "editor-b", `{}`)
	if wOrigRun.Code != 200 {
		t.Fatalf("run orig after duplicate: %d %s", wOrigRun.Code, wOrigRun.Body.String())
	}
	if len(seenAuths) != 2 || seenAuths[1] != "Bearer "+origSecret {
		t.Fatalf("orig request lost stored secret after move/duplicate: %v", seenAuths)
	}
}
