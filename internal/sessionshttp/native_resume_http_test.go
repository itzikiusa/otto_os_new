package sessionshttp

import (
	"context"
	"encoding/json"
	"testing"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func resumeHTTPRow(t *testing.T, f *fixture, native bool) sessionmodel.Session {
	t.Helper()
	meta := json.RawMessage(`{}`)
	if native {
		meta = json.RawMessage(`{"agent_transport":"codex_app_server"}`)
	}
	row, e := f.repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws.ID, Kind: sessionmodel.Agent, Provider: "codex", Title: "resume policy", CWD: f.ws.RootPath, CreatedBy: f.users["owner"].ID, Meta: meta})
	if e != nil {
		t.Fatal(e)
	}
	return row
}
func TestNativeHTTPResumePreservesLifecyclePolicyAndShareDenial(t *testing.T) {
	f := setup(t)
	row := resumeHTTPRow(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/control/resume"
	body := `{"epoch":"1"}`
	for _, tc := range []struct {
		name, user string
		code       int
		headers    []string
	}{
		{"human reaches checked native boundary", "owner", 409, nil},
		{"own managed agent retains lifecycle arm", "owner", 409, []string{"X-Fixture-Agent", row.ID}},
		{"unrelated agent denied", "owner", 403, []string{"X-Fixture-Agent", "unrelated"}},
		{"another editor not owner", "other", 403, nil}, {"viewer denied", "viewer", 403, nil}, {"outside workspace denied", "outsider", 403, nil}, {"unauthenticated", "", 401, nil},
		{"MCP only denied", "owner", 403, []string{"X-Fixture-MCP", "yes"}},
		{"exact editor share cannot launch", "owner", 403, []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "editor"}},
		{"exact viewer share cannot launch", "owner", 403, []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "viewer"}},
		{"pending OTP denied", "owner", 403, []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "editor", "X-Fixture-Pending", "yes"}},
		{"wrong shared identity denied", "owner", 403, []string{"X-Fixture-Share", "foreign", "X-Fixture-Role", "editor"}},
	} {
		t.Run(tc.name, func(t *testing.T) { expect(t, f.call(t, tc.user, "POST", path, body, tc.headers...), tc.code) })
	}
	if e := f.repo.MergeMeta(context.Background(), row.ID, json.RawMessage(`{"delegated_by":"lead"}`)); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "owner", "POST", path, body, "X-Fixture-Agent", "lead"), 409)
	expect(t, f.call(t, "owner", "GET", path, ""), 405)
	expect(t, f.call(t, "owner", "HEAD", path, ""), 405)
	if f.manager.IsLive(row.ID) {
		t.Fatal("denied or PTY resume created a native/PTY child")
	}
}
func TestNativeHTTPResumeStrictExpectedEpochAndNoCallerSelectedIdentity(t *testing.T) {
	f := setup(t)
	row := resumeHTTPRow(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/control/resume"
	for _, body := range []string{`{}`, `{"epoch":9007199254740993}`, `{"epoch":"-1"}`, `{"epoch":"1.5"}`, `{"epoch":" 1"}`, `{"epoch":"18446744073709551616"}`, `{"epoch":"1","epoch":"2"}`, `{"epoch":"1"}{}`, `{"epoch":"1","thread_id":"foreign"}`, `{"epoch":"1","account_id":"foreign"}`, `{"epoch":"1","home":"/foreign"}`, `{"epoch":"1","method":"thread/start"}`, `{"epoch":"1","text":"must not resend"}`} {
		t.Run(body, func(t *testing.T) { expect(t, f.call(t, "owner", "POST", path, body), 400) })
	}
	// Exact decimal value reaches checked stale/no-identity validation, never a
	// lossy JavaScript-number path or an arbitrary native RPC proxy.
	expect(t, f.call(t, "owner", "POST", path, `{"epoch":"9007199254740993"}`), 409)
	fresh, e := f.repo.Get(context.Background(), row.ID)
	if e != nil || fresh.ProviderSessionID != nil || f.manager.IsLive(row.ID) {
		t.Fatal("invalid/stale resume invented identity or a child", fresh, e)
	}
}
