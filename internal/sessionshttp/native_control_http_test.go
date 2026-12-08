package sessionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

// These tests use the actual mounted dispatcher, durable private rows and real
// auth/workspace/resource policy. No control interface or response is stubbed.
func nativeControlRow(t *testing.T, f *fixture, native bool) sessionmodel.Session {
	t.Helper()
	metadata := json.RawMessage(`{}`)
	if native {
		metadata = json.RawMessage(`{"agent_transport":"codex_app_server"}`)
	}
	row, err := f.repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws.ID, Kind: sessionmodel.Agent, Provider: "codex", Title: "native HTTP fixture", CWD: f.ws.RootPath, CreatedBy: f.users["owner"].ID, Meta: metadata})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestNativeHTTPControlReadUsesExistingSessionAndPTYDefaults(t *testing.T) {
	f := setup(t)
	row := nativeControlRow(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/control"
	w := f.call(t, "owner", http.MethodGet, path, "")
	expect(t, w, 200)
	var got struct {
		SessionID    string          `json:"session_id"`
		Transport    string          `json:"transport"`
		Epoch        string          `json:"epoch"`
		State        string          `json:"state"`
		Revision     string          `json:"revision"`
		ThreadID     *string         `json:"thread_id"`
		ActiveTurnID *string         `json:"active_turn_id"`
		Capabilities map[string]bool `json:"capabilities"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SessionID != row.ID || got.Transport != "pty" || got.Epoch != "0" || got.State != "pty" || got.Revision != "0" || got.ThreadID != nil || got.ActiveTurnID != nil {
		t.Fatalf("PTY identity/control changed: %s", w.Body.String())
	}
	for _, name := range []string{"start_turn", "interrupt", "resume", "native_questions", "command_approval", "file_approval", "steer", "turn_events"} {
		if enabled, ok := got.Capabilities[name]; !ok || enabled {
			t.Fatalf("PTY falsely advertises native capability %q: %s", name, w.Body.String())
		}
	}
	head := f.call(t, "owner", http.MethodHead, path, "")
	expect(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Type") != "application/json" {
		t.Fatal("HEAD control wire contract", head.Body.String(), head.Header())
	}
	fresh, err := f.repo.Get(context.Background(), row.ID)
	if err != nil || fresh.ProviderSessionID != nil || f.manager.IsLive(row.ID) {
		t.Fatal("GET control started a process or invented a thread", fresh, err)
	}
}

func TestNativeHTTPControlPreservesOperationSpecificInputPolicy(t *testing.T) {
	f := setup(t)
	row := nativeControlRow(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/control"
	for _, tc := range []struct {
		name, user string
		status     int
		headers    []string
	}{
		{"unauthenticated", "", 401, nil}, {"other-editor", "other", 403, nil}, {"viewer", "viewer", 403, nil}, {"outside-workspace", "outsider", 403, nil}, {"MCP-only", "owner", 403, []string{"X-Fixture-MCP", "yes"}},
	} {
		t.Run(tc.name, func(t *testing.T) { expect(t, f.call(t, tc.user, "GET", path, "", tc.headers...), tc.status) })
	}
	for _, action := range []string{"attach", "turn", "interrupt"} {
		body := `{"epoch":"1"}`
		if action == "turn" {
			body = `{"epoch":"1","text":"hello"}`
		}
		if action == "interrupt" {
			body = `{"epoch":"1","expected_turn_id":"turn-one"}`
		}
		for _, tc := range []struct {
			name, user string
			status     int
			headers    []string
		}{
			{"own-agent-reaches-transport-check", "owner", 409, []string{"X-Fixture-Agent", row.ID}},
			{"unrelated-agent-remains-denied", "owner", 403, []string{"X-Fixture-Agent", "another-session"}},
			{"MCP-only-remains-denied", "owner", 403, []string{"X-Fixture-MCP", "yes"}},
			{"viewer-cannot-input", "viewer", 403, nil}, {"another-editor-not-owner", "other", 403, nil},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				expect(t, f.call(t, tc.user, "POST", path+"/"+action, body, tc.headers...), tc.status)
			})
		}
		shareStatus := 409
		if action == "attach" {
			shareStatus = 403
		} // Shared /input permits Send/Stop, not lifecycle attach/resume.
		t.Run(action+"/same-session-share-editor", func(t *testing.T) {
			expect(t, f.call(t, "owner", "POST", path+"/"+action, body, "X-Fixture-Share", row.ID, "X-Fixture-Role", "editor"), shareStatus)
		})
		for _, tc := range []struct {
			name    string
			headers []string
		}{
			{"share-viewer", []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "viewer"}},
			{"share-wrong-session", []string{"X-Fixture-Share", "another-session", "X-Fixture-Role", "editor"}},
			{"share-OTP-pending", []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "editor", "X-Fixture-Pending", "yes"}},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) { expect(t, f.call(t, "owner", "POST", path+"/"+action, body, tc.headers...), 403) })
		}
	}
	for _, role := range []string{"viewer", "editor"} {
		t.Run("same-session-share-control-read/"+role, func(t *testing.T) {
			expect(t, f.call(t, "owner", "GET", path, "", "X-Fixture-Share", row.ID, "X-Fixture-Role", role), 200)
			expect(t, f.call(t, "owner", "HEAD", path, "", "X-Fixture-Share", row.ID, "X-Fixture-Role", role), 403)
		})
	}
	// Attach is lifecycle-like: preserve the existing delegated-worker exception
	// from AgentInputRule(...,true). Send/Stop retain raw-input's false arm;
	// existing /message cross-agent delivery remains a separate admitted route.
	if err := f.repo.MergeMeta(context.Background(), row.ID, json.RawMessage(`{"delegated_by":"lead-session"}`)); err != nil {
		t.Fatal(err)
	}
	expect(t, f.call(t, "owner", "POST", path+"/attach", `{"epoch":"1"}`, "X-Fixture-Agent", "lead-session"), 409)
	for _, action := range []string{"turn", "interrupt"} {
		body := `{"epoch":"1","text":"hello"}`
		if action == "interrupt" {
			body = `{"epoch":"1","expected_turn_id":"turn-one"}`
		}
		expect(t, f.call(t, "owner", "POST", path+"/"+action, body, "X-Fixture-Agent", "lead-session"), 403)
	}

}

func TestNativeHTTPStrictTypedBodiesRejectRPCAndLossyEpochs(t *testing.T) {
	f := setup(t)
	row := nativeControlRow(t, f, true)
	path := "/api/v1/sessions/" + row.ID + "/control"
	for _, tc := range []struct{ name, action, body string }{
		{"missing-epoch", "attach", `{}`}, {"numeric-epoch", "attach", `{"epoch":9007199254740993}`},
		{"negative", "attach", `{"epoch":"-1"}`}, {"fraction", "attach", `{"epoch":"1.5"}`}, {"whitespace", "attach", `{"epoch":" 1"}`}, {"overflow", "attach", `{"epoch":"18446744073709551616"}`},
		{"provider-thread-override", "attach", `{"epoch":"1","thread_id":"attacker-thread"}`}, {"arbitrary-method", "attach", `{"epoch":"1","method":"config/write","params":{}}`},
		{"home-override", "attach", `{"epoch":"1","home":"/some/account"}`}, {"duplicate-epoch", "attach", `{"epoch":"1","epoch":"2"}`}, {"trailing-object", "attach", `{"epoch":"1"}{}`},
		{"empty-text", "turn", `{"epoch":"1","text":""}`}, {"missing-text", "turn", `{"epoch":"1"}`}, {"array-text", "turn", `{"epoch":"1","text":[]}`}, {"turn-id-override", "turn", `{"epoch":"1","text":"hello","thread_id":"elsewhere"}`},
		{"missing-turn", "interrupt", `{"epoch":"1"}`}, {"empty-turn", "interrupt", `{"epoch":"1","expected_turn_id":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) { expect(t, f.call(t, "owner", "POST", path+"/"+tc.action, tc.body), 400) })
	}
	body := `{"epoch":"1","text":"` + strings.Repeat("é", 65537) + `"}`
	expect(t, f.call(t, "owner", "POST", path+"/turn", body), 400)
	if f.manager.IsLive(row.ID) {
		t.Fatal("invalid public body started native process")
	}
	fresh, err := f.repo.Get(context.Background(), row.ID)
	if err != nil || fresh.ProviderSessionID != nil {
		t.Fatal("invalid body persisted a caller-selected thread", fresh, err)
	}
}

func TestNativeHTTPPTYControlConflictAndClosedRPCSurface(t *testing.T) {
	f := setup(t)
	row := nativeControlRow(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/control"
	for _, tc := range []struct{ action, body string }{
		{"attach", `{"epoch":"1"}`}, {"turn", `{"epoch":"1","text":"do not write PTY input"}`}, {"interrupt", `{"epoch":"1","expected_turn_id":"captured"}`},
	} {
		t.Run(tc.action, func(t *testing.T) {
			expect(t, f.call(t, "owner", "POST", path+"/"+tc.action, tc.body), 409)
			expect(t, f.call(t, "owner", "GET", path+"/"+tc.action, ""), 405)
		})
	}
	for _, tail := range []string{"rpc", "steer", "requests/unowned/respond", "turn/extra"} {
		expect(t, f.call(t, "owner", "POST", path+"/"+tail, `{"method":"turn/start","params":{}}`), 404)
	}
}
