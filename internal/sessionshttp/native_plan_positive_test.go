//go:build (darwin || linux) && cgo

package sessionshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

// Reuses qualified HTTP owned-question peer/helpers unchanged. Only Plan
// setup moves from a direct Manager call to canonical public capability/turn.
func TestNativePlanHTTPActualPublicModeUsesAcknowledgedModelAndQuestionFlow(t *testing.T) {
	for _, mode := range []string{"numeric", "string"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			opts := f.handler.(*handler).o
			dir := t.TempDir()
			program, audit := filepath.Join(dir, "owned-question-peer"), filepath.Join(dir, "audit.json")
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			script := "#!/bin/sh\nexport OTTO_NATIVE_QUESTION_MANAGER_HELPER=http\nexport OTTO_NATIVE_QUESTION_MODE=" + mode + "\nexport OTTO_NATIVE_QUESTION_AUDIT=" + httpQuestionShellQuote(audit) + "\nexec " + httpQuestionShellQuote(exe) + " '-test.run=^TestNativeHTTPQuestionStdioPeer$'\n"
			if e = os.WriteFile(program, []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			f.registry.Reload(map[string]meta.ProviderOverride{"codex": {Cmd: program, Args: []string{}}})
			launch := sessionmanager.Options{DataDir: t.TempDir(), Home: t.TempDir(), Isolated: true, Activity: f.activity, NativeExperimentalQualifier: func(ctx context.Context, prepared pty.PreparedStdio) (string, error) {
				if e := ctx.Err(); e != nil {
					return "", e
				}
				if prepared.Program != program {
					return "", errors.New("fixture qualifier must inspect selected inner executable")
				}
				return "0.165.0", nil
			}}
			f.manager = sessionmanager.New(f.repo, opts.Events, f.registry, launch)
			opts.Manager = f.manager
			f.handler, e = New(opts)
			if e != nil {
				t.Fatal(e)
			}
			w := f.call(t, "owner", "POST", "/api/v1/workspaces/"+f.ws.ID+"/sessions", `{"kind":"agent","provider":"codex","meta":{"agent_transport":"codex_app_server","native_experimental_api":true}}`)
			expect(t, w, 200)
			var row sessionmodel.Session
			if e = json.Unmarshal(w.Body.Bytes(), &row); e != nil || row.ID == "" {
				t.Fatal(e, w.Body.String())
			}
			control, e := f.manager.NativeControl(context.Background(), row.ID)
			if e != nil {
				t.Fatal(e)
			}
			prefix := "/api/v1/sessions/" + row.ID
			expect(t, f.call(t, "owner", "POST", prefix+"/control/attach", `{"epoch":"`+control.Epoch+`"}`), 200)
			epoch, e := strconv.ParseUint(control.Epoch, 10, 64)
			if e != nil {
				t.Fatal(e)
			}
			// Public Plan must be explicitly advertised from the actual bound profile.
			advertised := f.call(t, "owner", "GET", prefix+"/control", "")
			expect(t, advertised, 200)
			var capability struct {
				Capabilities map[string]bool `json:"capabilities"`
			}
			if e = json.Unmarshal(advertised.Body.Bytes(), &capability); e != nil || !capability.Capabilities["plan_mode"] {
				t.Fatal("qualified actual ACK model does not advertise Plan", advertised.Body.String(), e)
			}
			expect(t, f.call(t, "owner", "POST", prefix+"/control/turn", `{"epoch":"`+control.Epoch+`","text":"ask fixture question","mode":"plan"}`), 200)
			var pending sessionmanager.NativeRequestsSnapshot
			httpQuestionWait(t, "owned native question never reached public read", func() bool { pending = httpQuestionSnapshot(t, f, row.ID); return len(pending.Requests) == 1 })
			q := pending.Requests[0]
			if q.Kind != "question" || q.State != "pending" || !q.Blocking || q.ThreadID != httpQuestionThread || q.TurnID != httpQuestionTurn || len(q.Questions) != 1 || !q.Questions[0].Secret {
				t.Fatal("actual question DTO lost native identity/state", q)
			}
			path := prefix + "/control/requests/" + q.ID + "/answer"
			answer := `{"epoch":"` + q.Epoch + `","answers":{"fixture_choice":["` + httpQuestionSecret + `"]}}`
			expect(t, f.call(t, "owner", "POST", path, answer, "X-Fixture-Agent", row.ID), 403)
			expect(t, f.call(t, "owner", "POST", path, answer, "X-Fixture-Share", row.ID, "X-Fixture-Role", "editor"), 403)
			expect(t, f.call(t, "owner", "POST", path, `{"epoch":"`+strconv.FormatUint(epoch+1, 10)+`","answers":{"fixture_choice":["Alpha"]}}`), 409)
			expect(t, f.call(t, "owner", "POST", path, `{"epoch":"`+q.Epoch+`","answers":{"unknown":["Alpha"]}}`), 400)
			wr := workspaces.New(f.store)
			if e = wr.SetMember(context.Background(), f.ws.ID, f.users["owner"].ID, workspaces.Viewer); e != nil {
				t.Fatal(e)
			}
			expect(t, f.call(t, "owner", "POST", path, answer), 403)
			if e = wr.SetMember(context.Background(), f.ws.ID, f.users["owner"].ID, workspaces.Admin); e != nil {
				t.Fatal(e)
			}
			w = f.call(t, "owner", "POST", path, answer)
			expect(t, w, 200)
			if strings.Contains(w.Body.String(), httpQuestionSecret) {
				t.Fatal("answer echoed into display snapshot")
			}
			var submitted sessionmanager.NativeRequestsSnapshot
			if e = json.Unmarshal(w.Body.Bytes(), &submitted); e != nil || len(submitted.Requests) != 1 || submitted.Requests[0].ID != q.ID || submitted.Requests[0].State != "submitted" {
				t.Fatal("HTTP ACK fabricated resolution or lost actual submitted state", w.Body.String(), e)
			}
			expect(t, f.call(t, "owner", "POST", path, answer), 409)
			if e = os.WriteFile(audit+".resolve", nil, 0600); e != nil {
				t.Fatal(e)
			}
			httpQuestionWait(t, "typed server resolution did not remove the actual request", func() bool { return len(httpQuestionSnapshot(t, f, row.ID).Requests) == 0 })
			httpQuestionWait(t, "real terminal turn did not complete", func() bool {
				next, e := f.manager.NativeControl(context.Background(), row.ID)
				return e == nil && next.State == "idle" && next.ActiveTurnID == nil
			})
			var recorded httpQuestionAudit
			raw, e := os.ReadFile(audit)
			if e != nil || json.Unmarshal(raw, &recorded) != nil {
				t.Fatal("owned peer audit missing", e)
			}
			want := `0`
			if mode == "string" {
				want = `"0"`
			}
			if len(recorded.ResponseIDs) != 1 || string(recorded.ResponseIDs[0]) != want || !recorded.Experimental {
				t.Fatal("response changed exact native RPC identity/profile", recorded)
			}
			var databaseSeq int
			var databaseName, databasePath string
			if e = f.store.Reader.QueryRow("PRAGMA database_list").Scan(&databaseSeq, &databaseName, &databasePath); e != nil || databaseName != "main" || databasePath == "" {
				t.Fatal("actual private state DB identity unavailable", e)
			}
			for _, root := range []string{launch.DataDir, launch.Home, dir, filepath.Dir(databasePath)} {
				if e = filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
					if e != nil {
						return e
					}
					if d.Type().IsRegular() {
						raw, e := os.ReadFile(path)
						if e != nil {
							return e
						}
						if bytes.Contains(raw, []byte(httpQuestionSecret)) {
							return errors.New("answer persisted in owned data/home/audit")
						}
					}
					return nil
				}); e != nil {
					t.Fatal(e)
				}
			}
		})
	}
}
