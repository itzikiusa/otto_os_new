package sessionshttp

import (
	"context"
	"encoding/json"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"testing"
)

func relayRow(t *testing.T, f *fixture, title, creator, provider string, kind sessionmodel.Kind, meta string) sessionmodel.Session {
	t.Helper()
	s, e := f.repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws.ID, Kind: kind, Provider: provider, Title: title, CWD: f.ws.RootPath, CreatedBy: f.users[creator].ID, Meta: json.RawMessage(meta)})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func relayJSON(t *testing.T, f *fixture, user, action, body string, headers ...string) map[string]any {
	t.Helper()
	r := f.call(t, user, "POST", "/api/v1/workspaces/"+f.ws.ID+"/"+action, body, headers...)
	expect(t, r, 200)
	var out map[string]any
	if e := json.Unmarshal(r.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func TestWorkspaceRelaySourceAddressesAndFailedDeliveryRemainDistinct(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	relayRow(t, f, "Ronaldo", "other", "claude", sessionmodel.Agent, `{"name_handle":"ronaldo","name_full":"Cristiano Ronaldo"}`)
	relayRow(t, f, "Forbidden", "owner", "claude", sessionmodel.Agent, `{"name_handle":"forbidden"}`)
	arch := relayRow(t, f, "Archived", "other", "claude", sessionmodel.Agent, `{}`)
	if e := f.repo.SetArchived(ctx, arch.ID, true); e != nil {
		t.Fatal(e)
	}
	dead := relayRow(t, f, "Ended", "other", "claude", sessionmodel.Agent, `{}`)
	if e := f.repo.UpdateStatus(ctx, dead.ID, sessionmodel.Exited); e != nil {
		t.Fatal(e)
	}
	relayRow(t, f, "Connection", "other", "shell", sessionmodel.Connection, `{}`)
	for _, input := range []string{"ronaldo: list the files", "Cristiano: list the files"} {
		r := relayJSON(t, f, "other", "relay", `{"text":"`+input+`"}`)
		if r["unaddressed"] != false || r["broadcast"] != false || r["text"] != "list the files" || len(r["session_ids"].([]any)) != 0 {
			t.Fatal(r)
		}
	}
	for _, input := range []string{"forbidden: private", "Archived: private", "Ended: private", "Connection: private", "zzqqxx build the feature"} {
		r := relayJSON(t, f, "other", "relay", `{"text":" `+input+` "}`)
		if r["unaddressed"] != true || r["text"] != input || len(r["session_ids"].([]any)) != 0 {
			t.Fatal(r)
		}
	}
	r := relayJSON(t, f, "other", "relay", `{"text":"all: stand by"}`)
	if r["broadcast"] != true || r["unaddressed"] != false || r["text"] != "stand by" {
		t.Fatal(r)
	}
}
func TestWorkspaceFanoutSourceRequestAuthAndExtraction(t *testing.T) {
	f := setup(t)
	for _, action := range []string{"relay", "broadcast"} {
		path := "/api/v1/workspaces/" + f.ws.ID + "/" + action
		expect(t, f.call(t, "viewer", "POST", path, `{"text":"hello"}`), 403)
		expect(t, f.call(t, "outsider", "POST", path, `{"text":"hello"}`), 403)
		expect(t, f.call(t, "other", "POST", path, `{"text":"hello"}`, "X-Fixture-MCP", "yes"), 403)
		expect(t, f.call(t, "other", "POST", path, `{"text":"hello"}`, "X-Fixture-Share", "share", "X-Fixture-Role", "editor"), 403)
		expect(t, f.call(t, "other", "POST", path, `{"text":"  "}`), 400)
		expect(t, f.call(t, "other", "POST", path, `{"text":false}`), 422)
		expect(t, f.call(t, "other", "GET", path, ""), 405)
	}
	for _, body := range []string{`{"text":"hello"}`, `{"text":"hello","session_ids":[]}`, `{"text":"hello","session_ids":["absent"]}`} {
		r := relayJSON(t, f, "other", "broadcast", body)
		if len(r["session_ids"].([]any)) != 0 {
			t.Fatal(r)
		}
	}
	path := "/api/v1/workspaces/" + f.ws.ID + "/broadcast"
	expect(t, f.call(t, "other", "POST", path, `{"text":"hello","session_ids":[3]}`), 422)
}
func TestWorkspaceRelayAgentRuleFiltersSiblingShellAndKeepsOwn(t *testing.T) {
	f := setup(t)
	own := relayRow(t, f, "Own shell", "other", "shell", sessionmodel.Agent, `{"name_handle":"own"}`)
	relayRow(t, f, "Foreign shell", "other", "shell", sessionmodel.Agent, `{"name_handle":"othershell"}`)
	relayRow(t, f, "Sibling agent", "other", "claude", sessionmodel.Agent, `{"name_handle":"claude"}`)
	for _, tc := range []struct {
		text        string
		unaddressed bool
	}{{"own: yes", false}, {"othershell: no", true}, {"claude: yes", false}} {
		r := relayJSON(t, f, "other", "relay", `{"text":"`+tc.text+`"}`, "X-Fixture-Agent", own.ID)
		if r["unaddressed"] != tc.unaddressed {
			t.Fatal(tc, r)
		}
	}
}
