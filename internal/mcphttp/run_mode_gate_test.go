package mcphttp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMountedMCPSavedRunModeGate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	created := f.request(t, "root", http.MethodPost, "/api/v1/workspaces/ws/mcp/servers", `{"name":"fixture-mode","command":"/fixture/never-run"}`)
	var initial struct {
		ID string `json:"id"`
	}
	if created.Code != http.StatusOK || json.Unmarshal(created.Body.Bytes(), &initial) != nil || initial.ID == "" {
		t.Fatal("failed to create disabled synthetic server")
	}
	path := "/api/v1/mcp/servers/" + initial.ID
	type server struct {
		Managed     bool   `json:"managed"`
		Description string `json:"description"`
		Supported   *bool  `json:"run_mode_switch_supported"`
	}
	listed := f.request(t, "root", http.MethodGet, "/api/v1/workspaces/ws/mcp/servers", "")
	var rows []server
	if listed.Code != http.StatusOK || json.Unmarshal(listed.Body.Bytes(), &rows) != nil ||
		len(rows) != 1 || rows[0].Supported == nil || *rows[0].Supported {
		t.Fatal("CP1 omitted the saved run-mode capability")
	}

	denied := f.request(t, "outsider", http.MethodPatch, path, `{"runs":"native"}`)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("CP4 did not preserve the workspace gate, status=%d", denied.Code)
	}
	refused := f.request(t, "root", http.MethodPatch, path, `{"runs":"native","description":"must roll back"}`)
	if refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), "unavailable") {
		t.Fatalf("CP4 falsely accepted a run-mode switch, status=%d", refused.Code)
	}
	detail := f.request(t, "root", http.MethodGet, path, "")
	var saved struct {
		Server server `json:"server"`
	}
	if detail.Code != http.StatusOK || json.Unmarshal(detail.Body.Bytes(), &saved) != nil ||
		saved.Server.Supported == nil || *saved.Server.Supported || !saved.Server.Managed || saved.Server.Description != "" {
		t.Fatal("CP3 reported a changed server or omitted the saved run-mode capability")
	}

	for _, body := range []string{`{"description":"omitted"}`, `{"description":"kept editable","runs":null}`} {
		if edited := f.request(t, "root", http.MethodPatch, path, body); edited.Code != http.StatusOK {
			t.Fatalf("ordinary CP4 edit returned %d", edited.Code)
		}
	}
	detail = f.request(t, "root", http.MethodGet, path, "")
	if detail.Code != http.StatusOK || json.Unmarshal(detail.Body.Bytes(), &saved) != nil || saved.Server.Description != "kept editable" {
		t.Fatal("CP4 stopped accepting an ordinary edit with explicit null runs")
	}
}
