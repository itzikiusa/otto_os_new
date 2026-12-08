package sessionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"otto/internal/access"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func TestSavedSessionDetailPreservesAgentSettingsAndAdmission(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	owner := f.users["owner"]
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	row, err := f.repo.Create(ctx, sessionsrepo.NewSession{
		WorkspaceID: f.ws.ID, Kind: sessionmodel.Agent, Provider: "codex", Title: "Previously saved",
		CWD: f.ws.RootPath, CreatedBy: owner.ID,
		Meta: json.RawMessage(`{"mcp_profiles":["saved-two","saved-one"],"model":"configured-model","legacy_choice":null,"custom":{"value":9007199254740993}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.UpdateStatusKeepActivity(ctx, row.ID, sessionmodel.Reconnectable); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SetArchived(ctx, row.ID, true); err != nil {
		t.Fatal(err)
	}

	// Count the mounted reader's calls while retaining real state and policy.
	h := f.handler.(*handler)
	load, observe := h.detail.load, h.detail.observe
	reads, observations := 0, 0
	h.detail.load = func(ctx context.Context, id string) (sessionmodel.Session, error) {
		reads++
		return load(ctx, id)
	}
	h.detail.observe = func(ctx context.Context, id string) sessionmanager.ViewState {
		observations++
		return observe(ctx, id)
	}
	path := "/api/v1/sessions/" + row.ID
	for _, tc := range []struct {
		user, method string
		status       int
		reads        int
		headers      []string
	}{
		{"", http.MethodGet, 401, 0, nil},
		{"owner", http.MethodGet, 403, 0, []string{"X-Fixture-MCP", "yes"}},
		{"owner", http.MethodGet, 403, 0, []string{"X-Fixture-Share", row.ID, "X-Fixture-Pending", "yes"}},
		{"owner", http.MethodHead, 403, 0, nil}, // Existing HEAD requires Agents Edit.
		{"other", http.MethodGet, 403, 1, nil},  // May read only for session authorization.
		{"viewer", http.MethodGet, 403, 1, nil},
		{"outsider", http.MethodGet, 403, 1, nil},
	} {
		reads = 0
		w := f.call(t, tc.user, tc.method, path, "", tc.headers...)
		expect(t, w, tc.status)
		if reads != tc.reads || observations != 0 {
			t.Fatalf("%s %s %v: %d reads, %d observations", tc.user, tc.method, tc.headers, reads, observations)
		}
	}
	read := func(user string, headers ...string) map[string]json.RawMessage {
		t.Helper()
		reads, observations = 0, 0
		w := f.call(t, user, http.MethodGet, path, "", headers...)
		expect(t, w, 200)
		if reads != 1 || observations != 1 {
			t.Fatalf("authorized read: %d reads, %d observations", reads, observations)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{"id": `"` + row.ID + `"`, "archived": "true", "status": `"reconnectable"`, "live": "false", "viewers": "0", "held": "false"} {
			if string(fields[key]) != want {
				t.Fatalf("%s=%s, want %s", key, fields[key], want)
			}
		}
		return fields
	}
	first := read("owner")
	if string(first["meta"]) != string(row.Meta) {
		t.Fatalf("saved metadata changed: %s versus %s", first["meta"], row.Meta)
	}
	if shared := read("owner", "X-Fixture-Share", row.ID, "X-Fixture-Role", "viewer"); string(shared["meta"]) != string(first["meta"]) {
		t.Fatal("admitted share lost existing settings")
	}
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, owner.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	expect(t, f.call(t, "owner", http.MethodPatch, path, `{"meta":{"mcp_profiles":["new-profile"]}}`), 200)
	updated, err := f.repo.Get(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := read("owner"); string(got["meta"]) != string(updated.Meta) || string(got["meta"]) == string(first["meta"]) {
		t.Fatalf("reopen did not read the latest stored metadata: %s", got["meta"])
	}
	w := f.call(t, "root", http.MethodHead, path, "")
	expect(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("HEAD emitted a body or lost content type: %v", w.Result())
	}
	if f.manager.LiveCount() != 0 {
		t.Fatal("saved settings read started a session")
	}
}
