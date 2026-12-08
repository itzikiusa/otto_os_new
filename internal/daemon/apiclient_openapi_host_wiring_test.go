package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/identity"
	"otto/internal/workspaces"
)

func TestAPIClientHostOpenAPIWorkerWiringAdmissionAndScopes(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)

	var workerCalls atomic.Int32
	var decline atomic.Bool
	exporter := func(_ context.Context, col apiclient.Collection, reqs []apiclient.Request) (map[string]any, error) {
		workerCalls.Add(1)
		if decline.Load() {
			return nil, errors.New("worker declined")
		}
		return apiclient.CollectionToOpenAPI(col, reqs), nil
	}

	r, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		OpenAPIExporter: exporter,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)

	w := f.call(h, "POST", f.path("collections"), `{"name":"Billing API"}`)
	if w.Code != 200 {
		t.Fatalf("create collection: %d %s", w.Code, w.Body.String())
	}
	var col apiclient.Collection
	if err := json.Unmarshal(w.Body.Bytes(), &col); err != nil {
		t.Fatal(err)
	}
	w = f.call(h, "POST", f.path("requests"), `{"collection_id":"`+col.ID+`","name":"Get Invoice","method":"GET","url":"https://api.example.test/v1/invoices"}`)
	if w.Code != 200 {
		t.Fatalf("create request: %d %s", w.Code, w.Body.String())
	}
	openapiPath := f.path("collections/" + col.ID + "/openapi")

	// 1. Authorized owner GET invokes wired optional exporter and matches native bytes.
	got := f.call(h, "GET", openapiPath, "")
	if got.Code != 200 || workerCalls.Load() != 1 {
		t.Fatalf("expected 200 and 1 worker call, got code=%d calls=%d body=%s", got.Code, workerCalls.Load(), got.Body.String())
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
		t.Fatalf("wired exporter bytes mismatch:\ngot=%s\nwant=%s", got.Body.String(), nativeBytes)
	}

	// 2. Worker decline transparently falls back to native CollectionToOpenAPI with identical bytes.
	decline.Store(true)
	fb := f.call(h, "GET", openapiPath, "")
	if fb.Code != 200 || workerCalls.Load() != 2 || !bytes.Equal(bytes.TrimSpace(fb.Body.Bytes()), nativeBytes) {
		t.Fatalf("fallback failed: code=%d calls=%d body=%s", fb.Code, workerCalls.Load(), fb.Body.String())
	}

	// 3. Ordinary HTTP admission: HEAD allowed for root (empty body), POST rejected 405 with Allow: GET,HEAD.
	headResp := f.call(h, "HEAD", openapiPath, "")
	if headResp.Code != 200 || headResp.Body.Len() != 0 {
		t.Fatalf("HEAD openapi: code=%d len=%d", headResp.Code, headResp.Body.Len())
	}
	postResp := f.call(h, "POST", openapiPath, "")
	if postResp.Code != 405 || postResp.Header().Get("Allow") != "GET,HEAD" {
		t.Fatalf("POST openapi: code=%d allow=%q", postResp.Code, postResp.Header().Get("Allow"))
	}

	// 4. Unauthenticated request rejected 401 before exporter invocation.
	beforeCalls := workerCalls.Load()
	unauthReq := httptest.NewRequest("GET", openapiPath, nil)
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != 401 || workerCalls.Load() != beforeCalls {
		t.Fatalf("unauth openapi: code=%d calls_delta=%d", unauthRec.Code, workerCalls.Load()-beforeCalls)
	}

	// 5. Scope validation: viewer with api_client:view + workspace membership admitted; non-member rejected 403.
	viewer, err := identity.New(f.store).Create(ctx, "openapi-viewer", "not-used", "openapi-viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	viewerTok, err := f.tokens.Issue(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.policy.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	nonMemberReq := httptest.NewRequest("GET", openapiPath, nil)
	nonMemberReq.Header.Set("Authorization", "Bearer "+viewerTok)
	nonMemberRec := httptest.NewRecorder()
	h.ServeHTTP(nonMemberRec, nonMemberReq)
	if nonMemberRec.Code != 403 || workerCalls.Load() != beforeCalls {
		t.Fatalf("non-member viewer must fail 403 before exporter: code=%d delta=%d", nonMemberRec.Code, workerCalls.Load()-beforeCalls)
	}
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	memberReq := httptest.NewRequest("GET", openapiPath, nil)
	memberReq.Header.Set("Authorization", "Bearer "+viewerTok)
	memberRec := httptest.NewRecorder()
	h.ServeHTTP(memberRec, memberReq)
	if memberRec.Code != 200 || !bytes.Equal(bytes.TrimSpace(memberRec.Body.Bytes()), nativeBytes) {
		t.Fatalf("member viewer GET openapi failed: code=%d body=%s", memberRec.Code, memberRec.Body.String())
	}

	// 6. Viewer with api_client:view only is denied HEAD (policy requires api_client:edit for non-GET).
	viewerHeadReq := httptest.NewRequest("HEAD", openapiPath, nil)
	viewerHeadReq.Header.Set("Authorization", "Bearer "+viewerTok)
	viewerHeadRec := httptest.NewRecorder()
	h.ServeHTTP(viewerHeadRec, viewerHeadReq)
	if viewerHeadRec.Code != 403 {
		t.Fatalf("viewer HEAD openapi must fail 403: code=%d", viewerHeadRec.Code)
	}

	// 7. Optional package unavailable (OpenAPIExporter == nil) serves native OpenAPI identically.
	rNil, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rNil.Close() })
	hNil := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rNil)
	nilResp := f.call(hNil, "GET", openapiPath, "")
	if nilResp.Code != 200 || !bytes.Equal(bytes.TrimSpace(nilResp.Body.Bytes()), nativeBytes) {
		t.Fatalf("nil exporter fallback failed: code=%d body=%s", nilResp.Code, nilResp.Body.String())
	}
}
