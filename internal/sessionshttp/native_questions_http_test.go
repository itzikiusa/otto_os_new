package sessionshttp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func questionHTTPRow(t *testing.T, f *fixture, native bool) sessionmodel.Session {
	t.Helper()
	meta := json.RawMessage(`{}`)
	if native {
		meta = json.RawMessage(`{"agent_transport":"codex_app_server"}`)
	}
	row, e := f.repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws.ID, Kind: sessionmodel.Agent, Provider: "codex", CWD: f.ws.RootPath, CreatedBy: f.users["owner"].ID, Meta: meta})
	if e != nil {
		t.Fatal(e)
	}
	if native {
		if _, e = f.repo.ReserveNativeGeneration(context.Background(), row.ID, "", ""); e != nil {
			t.Fatal(e)
		}
	}
	return row
}
func TestNativeQuestionsHTTPHumanReadExactDTOAndInertHistory(t *testing.T) {
	f := setup(t)
	row := questionHTTPRow(t, f, true)
	ctx := context.Background()
	if _, e := f.store.Writer.ExecContext(ctx, "UPDATE session_agent_state SET epoch=?,revision=? WHERE session_id=?", int64(9007199254740993), int64(9007199254740995), row.ID); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/sessions/" + row.ID + "/control/requests"
	w := f.call(t, "owner", "GET", path, "")
	expect(t, w, 200)
	var got map[string]json.RawMessage
	if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if len(got) != 4 || string(got["session_id"]) != `"`+row.ID+`"` || string(got["epoch"]) != `"9007199254740993"` || string(got["revision"]) != `"9007199254740995"` || string(got["requests"]) != "[]" {
		t.Fatal("request snapshot must preserve exact identity/decimal strings and real empty array", w.Body.String())
	}
	head := f.call(t, "owner", "HEAD", path, "")
	expect(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD request content body")
	}
	fresh, e := f.repo.Get(ctx, row.ID)
	if e != nil || fresh.ProviderSessionID != nil || f.manager.IsLive(row.ID) {
		t.Fatal("requests GET launched or invented a native identity", fresh, e)
	}
}
func TestNativeQuestionsHTTPContentAndDecisionsRequireHumanCurrentSessionPolicy(t *testing.T) {
	f := setup(t)
	row := questionHTTPRow(t, f, true)
	base := "/api/v1/sessions/" + row.ID + "/control/requests"
	answer := base + "/nr_" + strings.Repeat("a", 64) + "/answer"
	for _, tc := range []struct {
		name, user string
		headers    []string
		code       int
	}{
		{"unauthenticated", "", nil, 401}, {"viewer", "viewer", nil, 403}, {"other editor", "other", nil, 403}, {"outside workspace", "outsider", nil, 403},
		{"own managed agent", "owner", []string{"X-Fixture-Agent", row.ID}, 403}, {"delegated agent", "owner", []string{"X-Fixture-Agent", "lead"}, 403},
		{"MCP only", "owner", []string{"X-Fixture-MCP", "yes"}, 403}, {"share editor", "owner", []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "editor"}, 403},
		{"share viewer", "owner", []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "viewer"}, 403}, {"OTP pending", "owner", []string{"X-Fixture-Share", row.ID, "X-Fixture-Role", "editor", "X-Fixture-Pending", "yes"}, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expect(t, f.call(t, tc.user, "GET", base, "", tc.headers...), tc.code)
			expect(t, f.call(t, tc.user, "POST", answer, `{"epoch":"1","answers":{"q":["A"]}}`, tc.headers...), tc.code)
		})
	}
	if f.manager.IsLive(row.ID) {
		t.Fatal("denied question request launched provider")
	}
}
func TestNativeQuestionsHTTPAnswerStrictBodyAndOpaqueHandle(t *testing.T) {
	f := setup(t)
	row := questionHTTPRow(t, f, true)
	base := "/api/v1/sessions/" + row.ID + "/control/requests/"
	path := base + "nr_" + strings.Repeat("a", 64) + "/answer"
	for _, body := range []string{`{}`, `{"epoch":1,"answers":{}}`, `{"epoch":"-1","answers":{}}`, `{"epoch":"18446744073709551616","answers":{}}`, `{"epoch":"1"}`, `{"epoch":"1","answers":null}`, `{"epoch":"1","answers":[]}`, `{"epoch":"1","answers":{"q":"A"}}`, `{"epoch":"1","answers":{"q":[1]}}`, `{"epoch":"1","answers":{"q":["A"],"q":["B"]}}`, `{"epoch":"1","answers":{},"epoch":"2"}`, `{"epoch":"1","answers":{},"answers":{}}`, `{"epoch":"1","answers":{},"raw_id":0}`, `{"epoch":"1","answers":{},"method":"request/respond"}`, `{"epoch":"1","answers":{}}{}`} {
		t.Run(body, func(t *testing.T) { expect(t, f.call(t, "owner", "POST", path, body), 400) })
	}
	for _, handle := range []string{"0", "request-id", "nr_" + strings.Repeat("a", 63), "nr_" + strings.Repeat("a", 65), "nr_" + strings.Repeat("A", 64), "nr_" + strings.Repeat("g", 64)} {
		t.Run(handle, func(t *testing.T) {
			expect(t, f.call(t, "owner", "POST", base+handle+"/answer", `{"epoch":"1","answers":{"q":["A"]}}`), 400)
		})
	}
	// Exact string reaches the real checked unknown/stale request boundary.
	expect(t, f.call(t, "owner", "POST", path, `{"epoch":"9007199254740993","answers":{"q":["A"]}}`), 409)
	expect(t, f.call(t, "owner", "GET", path, ""), 405)
	expect(t, f.call(t, "owner", "POST", strings.TrimSuffix(base, "/"), `{}`), 405)
	expect(t, f.call(t, "owner", "POST", path+"/extra", `{}`), 404)
	if f.manager.IsLive(row.ID) {
		t.Fatal("invalid or stale answers launched provider")
	}
}
func TestNativeQuestionsHTTPPTYHasNoDecisionProfile(t *testing.T) {
	f := setup(t)
	row := questionHTTPRow(t, f, false)
	base := "/api/v1/sessions/" + row.ID + "/control/requests"
	expect(t, f.call(t, "owner", "GET", base, ""), 409)
	expect(t, f.call(t, "owner", "POST", base+"/nr_"+strings.Repeat("a", 64)+"/answer", `{"epoch":"1","answers":{"q":["A"]}}`), 409)
	if f.manager.IsLive(row.ID) {
		t.Fatal("PTY question request started a child")
	}
}
