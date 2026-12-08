//go:build (darwin || linux) && cgo

package sessionshttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/activitymodel"
	"otto/internal/sessionmodel"
	"testing"
)

func bridgeNativeSession(t *testing.T, f *fixture, attach bool) (sessionmodel.Session, string, string) {
	t.Helper()
	audit := publicNativeRegistry(t, f)
	w := f.call(t, "other", "POST", "/api/v1/workspaces/"+f.ws.ID+"/sessions", `{"kind":"agent","provider":"codex","meta":{"agent_transport":"codex_app_server"}}`)
	expect(t, w, 200)
	var row sessionmodel.Session
	if e := json.Unmarshal(w.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	if row.ID == "" || !f.manager.IsLive(row.ID) || f.manager.LiveHandle(row.ID) != nil {
		t.Fatal("native fixture must own a live native transport without a PTY")
	}
	epoch, ok := publicControl(t, f, row.ID)["epoch"].(string)
	if !ok || epoch == "" {
		t.Fatal("native fixture lacks actual control epoch")
	}
	if attach {
		expect(t, f.call(t, "other", "POST", "/api/v1/sessions/"+row.ID+"/control/attach", `{"epoch":"`+epoch+`"}`), 200)
	}
	return row, audit, epoch
}
func bridgeNativeRequests(t *testing.T, audit string) []publicNativeWire {
	t.Helper()
	raw, e := os.ReadFile(audit)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		t.Fatal(e)
	}
	var rows []publicNativeWire
	if e = json.Unmarshal(raw, &rows); e != nil {
		t.Fatal(e)
	}
	return rows
}
func TestNativeServerMessageUsesAttachedTypedTurnAndRetainsSiblingException(t *testing.T) {
	for _, agent := range []string{"", "sibling-agent"} {
		t.Run("actor-"+agent, func(t *testing.T) {
			f := setup(t)
			row, audit, _ := bridgeNativeSession(t, f, true)
			path := "/api/v1/sessions/" + row.ID + "/message"
			headers := []string{}
			if agent != "" {
				headers = []string{"X-Fixture-Agent", agent}
			}
			w := f.call(t, "other", "POST", path, `{"text":"  shared native prompt  "}`, headers...)
			expect(t, w, 200)
			var delivered struct {
				SessionID string `json:"session_id"`
				Delivered bool   `json:"delivered"`
			}
			if e := json.Unmarshal(w.Body.Bytes(), &delivered); e != nil || delivered.SessionID != row.ID || !delivered.Delivered {
				t.Fatal("message bridge lost existing reply", w.Body.String(), e)
			}
			eventually(t, "native bridge lost original actor-attributed trail", func() bool {
				rows, e := f.activity.ListTrail(context.Background(), row.ID, 100)
				if e != nil {
					return false
				}
				for _, entry := range rows {
					if entry.Kind != activitymodel.TrailKindPrompt {
						continue
					}
					if agent == "" && entry.Source == activitymodel.TrailSourceUser && entry.Summary == "shared native prompt" {
						return true
					}
					if agent != "" && entry.Source == activitymodel.TrailSourceAgent && entry.Summary == "from session "+agent+": shared native prompt" {
						return true
					}
				}
				return false
			})
			rows := bridgeNativeRequests(t, audit)
			if len(rows) != 2 || rows[0].Method != "thread/start" || rows[1].Method != "turn/start" {
				t.Fatalf("explicit message must send once to already-attached thread, without resume/attach/PTY fallback: %+v", rows)
			}
			expect(t, f.call(t, "other", "POST", path, `{"text":"shared native prompt"}`, headers...), 409)
			if len(bridgeNativeRequests(t, audit)) != 2 {
				t.Fatal("busy native message replayed a turn")
			}
		})
	}
}
func TestNativeServerMessageNeverAttachesAndRetainsCredentialDenials(t *testing.T) {
	f := setup(t)
	row, audit, _ := bridgeNativeSession(t, f, false)
	path := "/api/v1/sessions/" + row.ID + "/message"
	expect(t, f.call(t, "other", "POST", path, `{"text":"shared native prompt"}`), 409)
	if len(bridgeNativeRequests(t, audit)) != 0 {
		t.Fatal("message implicitly attached/resumed a native thread")
	}
	for _, user := range []string{"viewer", "outsider"} {
		expect(t, f.call(t, user, "POST", path, `{"text":"shared native prompt"}`), 403)
	}
	expect(t, f.call(t, "other", "POST", path, `{"text":"shared native prompt"}`, "X-Fixture-Share", row.ID, "X-Fixture-Role", "editor"), 403)
	expect(t, f.call(t, "other", "POST", path, `{"text":"shared native prompt"}`, "X-Fixture-MCP", "yes"), 403)
	if len(bridgeNativeRequests(t, audit)) != 0 {
		t.Fatal("denied credential changed native transport state")
	}
}
func TestNativeServerRawInputNeverBecomesSendOrInterrupt(t *testing.T) {
	f := setup(t)
	row, audit, epoch := bridgeNativeSession(t, f, true)
	prefix := "/api/v1/sessions/" + row.ID
	for _, body := range []string{`{"text":"shared native prompt","submit":true}`, `{"text":"draft","submit":false}`, `{"text":"\u001b","submit":false}`} {
		expect(t, f.call(t, "other", "POST", prefix+"/input", body), 409)
	}
	if len(bridgeNativeRequests(t, audit)) != 1 {
		t.Fatal("raw input must not attach/resume/start/interrupt native transport")
	}
	expect(t, f.call(t, "other", "POST", prefix+"/control/turn", `{"epoch":"`+epoch+`","text":"shared native prompt"}`), 200)
	expect(t, f.call(t, "other", "POST", prefix+"/control/interrupt", `{"epoch":"`+epoch+`","expected_turn_id":"stale-turn"}`), 409)
	expect(t, f.call(t, "other", "POST", prefix+"/control/interrupt", `{"epoch":"`+epoch+`","expected_turn_id":"`+publicNativeTurn+`"}`), 200)
	rows := bridgeNativeRequests(t, audit)
	if len(rows) != 3 || rows[2].Method != "turn/interrupt" {
		t.Fatalf("explicit checked interrupt must preserve actual current turn identity: %+v", rows)
	}
}
