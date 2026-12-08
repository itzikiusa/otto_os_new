package sessionshttp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/activitymodel"
	"otto/internal/auth"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

func eventually(t *testing.T, why string, test func() bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if test() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(why)
}
func (f *fixture) agent(t *testing.T, name, provider string) sessionmodel.Session {
	t.Helper()
	file := filepath.Join(f.ws.RootPath, name+".input")
	script := `stty raw -echo; printf 'MESSAGE_READY'; cat > "$1"`
	row, e := f.manager.Create(context.Background(), f.ws, f.users["other"].ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", script, "fixture", file}, CWD: &f.ws.RootPath, Env: [][2]string{{"HOME", f.ws.RootPath}}})
	if e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual message fixture not ready", func() bool {
		h := f.manager.LiveHandle(row.ID)
		return h != nil && strings.Contains(strings.Join(h.ScreenRows(), "\n"), "MESSAGE_READY")
	})
	return row
}
func TestMessageRealSubmitActorTrailAndSiblingAgentConfinement(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	target := f.agent(t, "target", "fixture-agent")
	path := "/api/v1/sessions/" + target.ID + "/message"
	expect(t, f.call(t, "other", "POST", path, `{"text":"  human brief  "}`), 200)
	expected := "\x1b[200~human brief\x1b[201~\r"
	eventually(t, "message did not submit actual paste+Enter", func() bool {
		b, _ := os.ReadFile(filepath.Join(f.ws.RootPath, "target.input"))
		return string(b) == expected
	})
	expect(t, f.call(t, "other", "POST", path, `{"text":" sibling brief "}`, "X-Fixture-Agent", "sibling-agent"), 200)
	eventually(t, "message trail actor attribution missing", func() bool {
		rows, e := f.activity.ListTrail(ctx, target.ID, 100)
		if e != nil {
			return false
		}
		human, agent := false, false
		for _, row := range rows {
			if row.Kind != activitymodel.TrailKindPrompt {
				continue
			}
			if row.Source == activitymodel.TrailSourceUser && row.Summary == "human brief" {
				human = true
			}
			if row.Source == activitymodel.TrailSourceAgent && row.Summary == "from session sibling-agent: sibling brief" {
				agent = true
			}
		}
		return human && agent
	})
	shellAgent := f.agent(t, "shell-target", "shell")
	expect(t, f.call(t, "other", "POST", "/api/v1/sessions/"+shellAgent.ID+"/message", `{"text":"no shell sibling"}`, "X-Fixture-Agent", "sibling-agent"), 403)
	expect(t, f.call(t, "other", "POST", path, `{"text":" \n\t "}`), 400)
	expect(t, f.call(t, "outsider", "POST", path, `{"text":"no workspace"}`), 403)
	// Reload identity/role at actual input boundary, including disabled users.
	if e := workspaces.New(f.store).SetMember(ctx, f.ws.ID, f.users["other"].ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "other", "POST", path, `{"text":"revoked editor"}`), 403)
}
func TestOpenAgentUsesActualRegistryVerifiedPromptAndSourceMetadata(t *testing.T) {
	f := setup(t)
	program := filepath.Join(t.TempDir(), "prompt-fixture")
	script := `#!/bin/sh
stty raw -echo
printf 'READY'
dd bs=1 count=25 2>/dev/null > "$PWD/prompt-paste"
printf '\033[32mhello\033[0m fixture'
dd bs=1 count=1 2>/dev/null > "$PWD/prompt-enter"
printf 'DISPATCHED'
while IFS= read -r line; do :; done
`
	if e := os.WriteFile(program, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	f.registry.Reload(map[string]meta.ProviderOverride{"fixture": {Cmd: program, Args: []string{}, ResumeArgs: []string{"resume", "{sid}"}}})
	path := "/api/v1/workspaces/" + f.ws.ID + "/sessions/open"
	w := f.call(t, "other", "POST", path, `{"provider":" fixture ","title":" ","prompt":" hello fixture ","meta":{"delegated_by":"forged"}}`)
	expect(t, w, 200)
	var response struct {
		Session        sessionmodel.Session
		PromptDispatch string `json:"prompt_dispatch"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &response); e != nil {
		t.Fatal(e)
	}
	if response.PromptDispatch != "queued" || response.Session.Provider != "fixture" {
		t.Fatal(w.Body.String())
	}
	var m map[string]any
	_ = json.Unmarshal(response.Session.Meta, &m)
	if _, exists := m["delegated_by"]; exists {
		t.Fatal("forged lead persisted")
	}
	if m["work"].(map[string]any)["origin"] != "delegation" {
		t.Fatal(m)
	}
	eventually(t, "real verified opening prompt did not dispatch+record", func() bool {
		paste, _ := os.ReadFile(filepath.Join(f.ws.RootPath, "prompt-paste"))
		enter, _ := os.ReadFile(filepath.Join(f.ws.RootPath, "prompt-enter"))
		if string(paste) != "\x1b[200~hello fixture\x1b[201~" || string(enter) != "\r" {
			return false
		}
		rows, e := f.activity.ListTrail(context.Background(), response.Session.ID, 100)
		if e != nil {
			return false
		}
		for _, row := range rows {
			if row.Source == activitymodel.TrailSourceUser && row.Kind == activitymodel.TrailKindPrompt && row.Summary == "hello fixture" {
				return true
			}
		}
		return false
	})
	expect(t, f.call(t, "other", "POST", path, `{"provider":"","meta":false}`), 400)
	expect(t, f.call(t, "other", "POST", path, `{"provider":"fixture","meta":false}`), 400)
	expect(t, f.call(t, "viewer", "POST", path, `{"provider":false}`), 422)
}

type revokeMessagePolicy struct {
	Policy
	calls  int
	revoke func()
}

func (p *revokeMessagePolicy) Input(ctx context.Context, a auth.Context, s sessionmodel.Session) error {
	p.calls++
	if p.calls == 2 {
		p.revoke()
	}
	return p.Policy.Input(ctx, a, s)
}
func TestMessageRechecksActualIdentityBeforeEnterAndDoesNotRecordDeniedSubmit(t *testing.T) {
	f := setup(t)
	target := f.agent(t, "revocation", "fixture-agent")
	h := f.handler.(*handler)
	policy := &revokeMessagePolicy{Policy: h.o.Policy, revoke: func() {
		if _, e := f.store.Writer.Exec(`UPDATE users SET disabled=1 WHERE id=?`, f.users["other"].ID); e != nil {
			t.Fatal(e)
		}
	}}
	h.o.Policy = policy
	w := f.call(t, "other", "POST", "/api/v1/sessions/"+target.ID+"/message", `{"text":"revoked brief"}`)
	expect(t, w, 403)
	if policy.calls != 2 {
		t.Fatalf("input boundary calls=%d", policy.calls)
	}
	eventually(t, "actual paste missing before identity revocation", func() bool { b, _ := os.ReadFile(filepath.Join(f.ws.RootPath, "revocation.input")); return len(b) > 0 })
	input, e := os.ReadFile(filepath.Join(f.ws.RootPath, "revocation.input"))
	if e != nil || string(input) != "\x1b[200~revoked brief\x1b[201~" {
		t.Fatalf("revoked Enter was injected=%q %v", input, e)
	}
	trail, e := f.activity.ListTrail(context.Background(), target.ID, 100)
	if e != nil {
		t.Fatal(e)
	}
	for _, row := range trail {
		if row.Kind == activitymodel.TrailKindPrompt && row.Summary == "revoked brief" {
			t.Fatal("denied submit recorded as delivered")
		}
	}
}
func TestMessageSourceValidationOrderAndKindStatusErrors(t *testing.T) {
	f := setup(t)
	s := f.shell(t, "other", "sleep 20")
	path := "/api/v1/sessions/" + s.ID + "/message"
	expect(t, f.call(t, "outsider", "POST", path, `{"text":" "}`), 400)
	expect(t, f.call(t, "outsider", "POST", path, `{"text":null}`), 422)
	expect(t, f.call(t, "other", "POST", path, `{"text":"connection rejected"}`), 400)
	target := f.agent(t, "exited", "fixture-agent")
	if e := f.manager.KillSession(context.Background(), target.ID); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "other", "POST", "/api/v1/sessions/"+target.ID+"/message", `{"text":"inactive rejected"}`), 409)
}
