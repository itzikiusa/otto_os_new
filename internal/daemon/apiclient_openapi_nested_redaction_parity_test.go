package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/apiclienthttp"
)

func TestAPIClientOpenAPIWorkerOmitsAuthHeadersAndScriptsAcrossNestedFolders(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)

	var seenFrames []string
	exp := apiclienthttp.NewProtocolOpenAPIExporter(func(_ context.Context, frame []byte) ([]byte, error) {
		seenFrames = append(seenFrames, string(frame))
		var req struct {
			Version int `json:"version"`
			Input   struct {
				Collection apiclient.Collection `json:"collection"`
				Requests   []apiclient.Request  `json:"requests"`
			} `json:"input"`
		}
		if err := json.Unmarshal(frame, &req); err != nil {
			return nil, err
		}
		reply, err := json.Marshal(map[string]any{
			"version": 1,
			"output":  apiclient.CollectionToOpenAPI(req.Input.Collection, req.Input.Requests),
		})
		if err != nil {
			return nil, err
		}
		return append(reply, '\n'), nil
	})

	r, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		OpenAPIExporter: exp,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)

	// Create parent collection and nested child folder.
	wParent := f.call(h, "POST", f.path("collections"), `{"name":"Root Folder"}`)
	if wParent.Code != 200 {
		t.Fatalf("create parent: %d %s", wParent.Code, wParent.Body.String())
	}
	var parentCol apiclient.Collection
	if err := json.Unmarshal(wParent.Body.Bytes(), &parentCol); err != nil {
		t.Fatal(err)
	}
	wChild := f.call(h, "POST", f.path("collections"), `{"name":"Nested Folder","parent_id":"`+parentCol.ID+`"}`)
	if wChild.Code != 200 {
		t.Fatalf("create child: %d %s", wChild.Code, wChild.Body.String())
	}
	var childCol apiclient.Collection
	if err := json.Unmarshal(wChild.Body.Bytes(), &childCol); err != nil {
		t.Fatal(err)
	}

	// Seed requests in BOTH parent and nested child containing secret Authorization headers, Auth, and pre/post scripts.
	for _, target := range []struct {
		colID, name, path string
	}{
		{parentCol.ID, "Parent Op", "https://api.example.test/v1/root"},
		{childCol.ID, "Child Op", "https://api.example.test/v1/root/child"},
	} {
		payload, _ := json.Marshal(map[string]any{
			"collection_id": target.colID,
			"name":          target.name,
			"method":        "POST",
			"url":           target.path,
			"headers": []any{
				map[string]any{"key": "Authorization", "value": "Bearer super-secret-hdr-token", "enabled": true},
				map[string]any{"key": "X-Safe", "value": "public-value", "enabled": true},
			},
			"auth": map[string]any{"type": "bearer", "token": "super-secret-auth-field"},
			"extras": map[string]any{
				"docs_md":              "Safe public docs",
				"pre_request_script":   "console.log('secret-pre-script')",
				"post_response_script": "console.log('secret-post-script')",
			},
			"body_mode": "json",
			"body":      `{"ok":true}`,
		})
		wReq := f.call(h, "POST", f.path("requests"), string(payload))
		if wReq.Code != 200 {
			t.Fatalf("create request %s: %d %s", target.name, wReq.Code, wReq.Body.String())
		}
	}

	// Export both parent and nested child collections and assert:
	// 1. ZERO secret Authorization header, auth token, or scripts crossed the worker stdin pipe.
	// 2. HTTP response bytes match native CollectionToOpenAPI byte-for-byte.
	for _, col := range []apiclient.Collection{parentCol, childCol} {
		got := f.call(h, "GET", f.path("collections/"+col.ID+"/openapi"), "")
		if got.Code != 200 {
			t.Fatalf("export %s: %d %s", col.Name, got.Code, got.Body.String())
		}
		reqs, err := r.repo.ListRequests(ctx, f.workspace, &col.ID)
		if err != nil {
			t.Fatal(err)
		}
		nativeBytes, err := json.Marshal(apiclient.CollectionToOpenAPI(col, reqs))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(bytes.TrimSpace(got.Body.Bytes()), nativeBytes) {
			t.Fatalf("%s byte mismatch:\ngot=%s\nwant=%s", col.Name, got.Body.String(), nativeBytes)
		}
		if !bytes.Contains(got.Body.Bytes(), []byte("Safe public docs")) || !bytes.Contains(got.Body.Bytes(), []byte("X-Safe")) {
			t.Fatalf("%s missing expected safe metadata/header: %s", col.Name, got.Body.String())
		}
	}
	if len(seenFrames) != 2 {
		t.Fatalf("expected 2 worker frames (parent+child), got %d", len(seenFrames))
	}
	for i, frame := range seenFrames {
		for _, forbidden := range []string{"super-secret-hdr-token", "super-secret-auth-field", "secret-pre-script", "secret-post-script", "pre_request_script", "post_response_script"} {
			if strings.Contains(frame, forbidden) {
				t.Fatalf("frame %d leaked forbidden secret/script %q: %s", i, forbidden, frame)
			}
		}
	}
}
