//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestActualRunWebhookAcceptsSharedBridgeRootAndRejectsForeignRepo(t *testing.T) {
	r, _ := completeRunFixture(t, filepath.Join(t.TempDir(), "must-not-execute"))
	ctx := context.Background()
	db := r.o.Service.o.Store
	owner, e := identity.New(db).Create(ctx, "webhook-root", "unused-private", "Webhook owner", true)
	if e != nil {
		t.Fatal(e)
	}
	home, data := t.TempDir(), r.o.Service.o.DataDir
	mirror, e := channels.NewMirror(channels.MirrorOptions{Manager: r.o.Manager, Lifecycle: r.ctx, Home: &home, DataDir: &data, TempRoots: []string{t.TempDir()}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := mirror.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	bridge, e := channels.NewBridge(r.ctx, channels.BridgeOptions{Store: db, Manager: r.o.Manager, RootUserID: owner.ID, Mirror: mirror, Admission: channels.NewInboundAdmission()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bridge.Close)
	if e = channelsrepo.NewIntegrationsRepo(db).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "ws", Channel: channelmodel.Webhook, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if e = r.o.Secrets.Put("chan-bot-ws-webhook", "owned-shared-key"); e != nil {
		t.Fatal(e)
	}
	handler, e := NewRunWebhook(RunWebhookOptions{Runtime: r, Secrets: r.o.Secrets, Bridge: bridge})
	if e != nil {
		t.Fatal(e)
	}
	call := func(raw string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/webhooks/ws/run", strings.NewReader(raw))
		req.Header.Set("X-Otto-Webhook-Key", "owned-shared-key")
		req.Header.Set("Authorization", "Bearer deliberately-not-an-Otto-session")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	if _, e = db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('foreign','Foreign','/owned','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	foreign, e := r.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "foreign", Name: "foreign", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	var before, after int
	if e = db.Reader.QueryRow(`SELECT count(*) FROM otto_runs`).Scan(&before); e != nil {
		t.Fatal(e)
	}
	w := call(`{"source_kind":"channel","seed_text":"Owned request","repo_id":"` + foreign.ID + `"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "repo_id is not a repository registered in this workspace") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = db.Reader.QueryRow(`SELECT count(*) FROM otto_runs`).Scan(&after); e != nil || after != before {
		t.Fatal("foreign webhook wrote run", before, after, e)
	}
	// No repo is registered in this workspace. Launch is genuinely accepted, then
	// its real asynchronous source stage fails explicitly; no CLI can start.
	w = call(`{"seed_text":"Owned request","provider":"fixture","callback_url":"http://127.0.0.1:1/blocked","title":"forged title","created_by":"forged user"}`)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var accepted struct {
		Accepted bool   `json:"accepted"`
		RunID    string `json:"run_id"`
		Status   string `json:"status"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &accepted); e != nil || !accepted.Accepted || accepted.Status != "queued" || accepted.RunID == "" {
		t.Fatal(accepted, e)
	}
	deadline := time.Now().Add(2 * time.Second)
	var run Run
	for {
		run, e = r.o.Service.repo.Get(ctx, accepted.RunID)
		if e != nil {
			t.Fatal(e)
		}
		if run.Status.Terminal() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("real missing-repo source stage did not settle", run)
		}
		time.Sleep(time.Millisecond)
	}
	if run.CreatedBy != owner.ID || run.OriginKind != OriginWebhook || run.Title == "forged title" || run.CallbackURL == nil || *run.CallbackURL != "http://127.0.0.1:1/blocked" || run.Status != StatusFailed || run.Error == nil {
		t.Fatal(run)
	}
	if r.o.Manager.LiveCount() != 0 {
		t.Fatal("missing repo launched child")
	}
}
