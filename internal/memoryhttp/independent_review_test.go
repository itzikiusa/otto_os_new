package memoryhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/memory"
)

// Use actual persisted feature grants and workspace membership, rather than an
// unconditional test policy. The exceptional POST search policy is source
// otto-server/src/policy.rs:803-815; all other non-GET methods require Edit.
func reviewMemoryFixture(t *testing.T) fixture {
	t.Helper()
	f := privateFixture(t)
	grants := access.NewGrantsRepo(f.store)
	for _, user := range []string{"alice", "bob", "viewer"} {
		if err := grants.SetGrants(context.Background(), user, []access.Grant{{Feature: access.Product, Capability: access.Admin}}); err != nil {
			t.Fatal(err)
		}
	}
	f.h.o.Guard = func(r *http.Request, actor auth.Context, pattern string) error {
		need := access.Edit
		if r.Method == "GET" || pattern == "/api/v1/workspaces/{ws}/memory/search" {
			need = access.View
		}
		return grants.CheckGlobal(r.Context(), actor.EffectiveUser, access.Product, need, "memory feature denied")
	}
	return f
}

func TestReviewMemoryHTTPSourceAuthorityAndExtractionControls(t *testing.T) {
	f := reviewMemoryFixture(t)
	created := f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memories", bodyOf("private", "private review needle"))
	if created.Code != 200 {
		t.Fatal(created.Code, created.Body.String())
	}
	var item memory.Memory
	if err := json.Unmarshal(created.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/workspaces/ws/memories/" + item.ID
	for _, tc := range []struct {
		who, method, path, body string
		status                  int
	}{
		{"bob", "GET", path, "", 404},
		{"root", "GET", path, "", 200},
		{"bob", "GET", path + "/links", "", 404},
		{"bob", "GET", "/api/v1/workspaces/ws/memory/entities/" + item.ID + "/graph", "", 404},
		{"alice", "GET", "/api/v1/workspaces/other/memories?limit=bad", "", 400},
		{"alice", "POST", "/api/v1/workspaces/other/memories", `{}`, 422},
		{"alice", "POST", "/api/v1/workspaces/other/memories", bodyOf("shared", "foreign"), 403},
		{"viewer", "POST", "/api/v1/workspaces/ws/memory/search", `{"viewer":"alice","text":"needle"}`, 200},
	} {
		w := f.req(t, tc.who, tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Errorf("%s %s as %s: %d %s, want %d", tc.method, tc.path, tc.who, w.Code, w.Body.String(), tc.status)
		}
		if tc.who == "viewer" && strings.Contains(w.Body.String(), item.ID) {
			t.Error("untrusted viewer override exposed private memory")
		}
	}
	grants := access.NewGrantsRepo(f.store)
	if err := grants.SetGrants(context.Background(), "viewer", []access.Grant{{Feature: access.Product, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/v1/workspaces/ws/memories", "", 200},
		{"HEAD", "/api/v1/workspaces/ws/memories", "", 403},
		{"POST", "/api/v1/workspaces/ws/memory/search", `{}`, 200},
		{"POST", "/api/v1/workspaces/ws/memory/recall", `{"story_id":"s"}`, 403},
	} {
		w := f.req(t, "viewer", tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Errorf("Product View %s %s: %d %s, want %d", tc.method, tc.path, w.Code, w.Body.String(), tc.status)
		}
		if tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Error("HEAD response emitted body")
		}
	}
}

func TestReviewMemoryHTTPDefaultedNestedRefSequence(t *testing.T) {
	// Source otto-state/src/memory.rs:51-59 gives url and label serde(default),
	// hence the two-field positional struct is valid, with two explicit nulls
	// in its returned wire representation. The five outer fields remain required.
	f := reviewMemoryFixture(t)
	for _, refs := range []string{`[["file","file.go"]]`, `[["file","file.go",null]]`, `[["file","file.go",null,null]]`} {
		t.Run(refs, func(t *testing.T) {
			body := `{"scope":"workspace","kind":"fact","title":"ref","body":"body","source_kind":"manual","refs":` + refs + `}`
			w := f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memories", body)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"ref":"file.go","url":null,"label":null`) {
				t.Fatalf("source-defaulted reference: status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
}

func TestReviewMemoryHTTPUnsupportedMethodRunsSourceGuards(t *testing.T) {
	// The source protected Router::route_layer uses Endpoint::layer ->
	// MethodRouter::layer, which layers its method fallback too (Axum 0.8.9
	// routing/mod.rs:761-773 and method_routing.rs:966-991). Authentication and
	// feature guards therefore precede 405 on a matched, unsupported method.
	f := reviewMemoryFixture(t)
	path := "/api/v1/workspaces/ws/memories"
	if w := f.req(t, "", "PUT", path, ""); w.Code != 401 {
		t.Errorf("unauthenticated matched method: got %d, want 401", w.Code)
	}
	grants := access.NewGrantsRepo(f.store)
	if err := grants.SetGrants(context.Background(), "alice", []access.Grant{{Feature: access.Product, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	if w := f.req(t, "alice", "GET", path, ""); w.Code != 200 {
		t.Fatalf("actual View positive control: %d %s", w.Code, w.Body.String())
	}
	if w := f.req(t, "alice", "PUT", path, ""); w.Code != 403 {
		t.Errorf("View-only matched unsupported write: got %d, want 403", w.Code)
	}
	if w := f.req(t, "bob", "PUT", path, ""); w.Code != 405 {
		t.Errorf("authorized method fallback: got %d, want 405", w.Code)
	}
}
