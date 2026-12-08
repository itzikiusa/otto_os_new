package channelshttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"path/filepath"
	"testing"
)

func TestRetainedWebhookPUTDoesNotReadUnrelatedListenerRows(t *testing.T) {
	h, s, ss := channelHTTPFixture(t)
	repo := channelsrepo.NewIntegrationsRepo(s)
	if e := repo.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "other", Channel: channelmodel.Telegram, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Writer.ExecContext(context.Background(), `UPDATE workspace_integrations SET updated_at='private-corrupt-unrelated-timestamp' WHERE workspace_id='other'`); e != nil {
		t.Fatal(e)
	}
	w := channelHTTPCall(h, "PUT", "/api/v1/workspaces/w/integrations/webhook", "root", channelPut)
	// Source Webhook has no inbound listener token and skips uniqueness lookup.
	if w.Code != 200 {
		t.Fatalf("unrelated listener row blocked webhook update: %d %s", w.Code, w.Body.String())
	}
	if v, ok, e := ss.Get("chan-bot-w-webhook"); e != nil || !ok || v != "fixture-bot" {
		t.Fatal("actual webhook secret missing", ok, e)
	}
}
func TestRetainedSeedHomePreservesSymlinkParentTraversal(t *testing.T) {
	h, _, ss := channelHTTPFixture(t)
	root := t.TempDir()
	deep := filepath.Join(root, "physical", "deep")
	if e := os.MkdirAll(deep, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(deep, filepath.Join(root, "alias")); e != nil {
		t.Fatal(e)
	}
	config := filepath.Join(root, "physical", "claude_ade", ".loom.env")
	if e := os.MkdirAll(filepath.Dir(config), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(config, []byte("LOOM_DEFAULT_TELEGRAM_TOKEN=private-seed-token\n"), 0600); e != nil {
		t.Fatal(e)
	}
	// PathBuf::join retains the raw alias/.. until filesystem resolution.
	home := root + "/alias/.."
	o := h.o
	o.Home = &home
	o.LoomEnv = nil
	seeded, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	defer seeded.Close()
	w := channelHTTPCall(seeded, "POST", "/api/v1/workspaces/w/integrations/seed-from-loom", "root", "")
	var rows []channelmodel.Integration
	e = json.Unmarshal(w.Body.Bytes(), &rows)
	if w.Code != 200 || e != nil || len(rows) != 1 || rows[0].Channel != channelmodel.Telegram || rows[0].Enabled {
		t.Fatalf("raw HOME seed=%d %s error=%v", w.Code, w.Body.String(), e)
	}
	if v, ok, e := ss.Get("chan-bot-w-telegram"); e != nil || !ok || v != "private-seed-token" {
		t.Fatal("actual seed secret missing", ok, e)
	}
}
