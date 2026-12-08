package channels

import (
	"context"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"path/filepath"
	"testing"
)

func TestSeedActualPrivateLoomFixedSecretsDisabledRowsAndFallback(t *testing.T) {
	_, _, s := bridgeFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "private-loom")
	content := "# comment\nEMPTY=\n=ignored\nLOOM_PRIVATE_SLACK_TOKEN= xoxb-private \nLOOM_PRIVATE_SLACK_APP_TOKEN= xapp-private\nLOOM_DEFAULT_TELEGRAM_TOKEN= 123:fixture\nLOOM_PRIVATE_TELEGRAM_ALLOWED_USERS= 7,8\n"
	if e := os.WriteFile(path, []byte(content), 0600); e != nil {
		t.Fatal(e)
	}
	ss := secrets.NewFileStore(t.TempDir())
	rows, e := SeedFromLoom(context.Background(), SeedOptions{Store: s, Secrets: ss, LoomEnv: &path, WorkspaceID: "w"})
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	if rows[0].Channel != channelmodel.Slack || rows[0].Enabled || !rows[0].AgentReply || rows[0].ReplyInstructions != seedSlackInstructions || rows[1].AllowedUsers != "7,8" {
		t.Fatal(rows)
	}
	if v, ok, e := ss.Get("chan-app-w-slack"); e != nil || !ok || v != "xapp-private" {
		t.Fatal("fixed source key", ok, e)
	}
	if v, ok, e := ss.Get("chan-bot-w-telegram"); e != nil || !ok || v != "123:fixture" {
		t.Fatal("fallback", ok, e)
	}
	r, e := channelsrepo.NewIntegrationsRepo(s).Get(context.Background(), "w", channelmodel.Telegram)
	if e != nil || r == nil || r.Enabled {
		t.Fatal(r, e)
	}
}
func TestSeedMissingFileBeforeWorkspaceLookupAndStrictRead(t *testing.T) {
	_, _, s := bridgeFixture(t)
	ss := secrets.NewFileStore(t.TempDir())
	path := filepath.Join(t.TempDir(), "absent")
	rows, e := SeedFromLoom(context.Background(), SeedOptions{Store: s, Secrets: ss, LoomEnv: &path, WorkspaceID: "absent"})
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	if e = os.WriteFile(path, []byte{255}, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = SeedFromLoom(context.Background(), SeedOptions{Store: s, Secrets: ss, LoomEnv: &path, WorkspaceID: "w"}); e == nil {
		t.Fatal("invalid UTF8 accepted")
	}
}

func TestSeedDirectoryReadErrorPreservesSourceSinglePathAndOSMessage(t *testing.T) {
	_, _, s := bridgeFixture(t)
	path := t.TempDir()
	_, e := SeedFromLoom(context.Background(), SeedOptions{Store: s, Secrets: secrets.NewFileStore(t.TempDir()), WorkspaceID: "w", LoomEnv: &path})
	want := "internal: read " + path + ": Is a directory (os error 21)"
	if e == nil || e.Error() != want {
		t.Fatal(e, want)
	}
}
