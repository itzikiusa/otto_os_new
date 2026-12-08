package channelsrepo

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/channelmodel"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func ptr[T any](v T) *T { return &v }
func fixture(t *testing.T) (*IntegrationsRepo, *EmailSendersRepo, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	must(t, e)
	t.Cleanup(func() { s.Close() })
	_, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private',?,'2026-01-01T00:00:00Z')`, t.TempDir())
	must(t, e)
	_, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('owner','private','none','2026-01-01T00:00:00Z')`)
	must(t, e)
	return NewIntegrationsRepo(s), NewEmailSendersRepo(s), s
}
func TestSourceIntegrationActualUpsertReadRefsAndOpenFlag(t *testing.T) {
	r, _, s := fixture(t)
	ctx := context.Background()
	v, e := r.Get(ctx, "ws", channelmodel.Slack)
	must(t, e)
	if v != nil {
		t.Fatal(v)
	}
	refs, e := r.GetRefs(ctx, "ws", channelmodel.Slack)
	must(t, e)
	if refs != nil {
		t.Fatal(refs)
	}
	n := IntegrationInput{WorkspaceID: "ws", Channel: channelmodel.Slack, Enabled: true, BotTokenRef: ptr("opaque-private-ref"), AppTokenRef: ptr(""), AllowedUsers: "U1,U2", AgentReply: true, ReplyInstructions: "private instructions", ChannelID: "C1", PreferredCLI: "codex"}
	must(t, r.Upsert(ctx, n))
	v, e = r.Get(ctx, "ws", channelmodel.Slack)
	must(t, e)
	if v == nil || !v.HasBotToken || v.HasAppToken || v.OpenToAll || v.ChannelID != "C1" || v.PreferredCLI != "codex" {
		t.Fatal(v)
	}
	b, e := json.Marshal(v)
	must(t, e)
	if string(b) == "" {
		t.Fatal("wire")
	}
	refs, e = r.GetRefs(ctx, "ws", channelmodel.Slack)
	must(t, e)
	if refs == nil || refs.BotToken == nil || *refs.BotToken != "opaque-private-ref" || refs.AppToken == nil || *refs.AppToken != "" {
		t.Fatal(refs)
	}
	must(t, r.SetOpenToAll(ctx, "ws", channelmodel.Slack, true))
	n.BotTokenRef = nil
	n.AppTokenRef = nil
	n.ChannelID = "C2"
	must(t, r.Upsert(ctx, n))
	v, e = r.Get(ctx, "ws", channelmodel.Slack)
	must(t, e)
	if !v.OpenToAll || !v.HasBotToken || v.ChannelID != "C2" {
		t.Fatal(v)
	}
	n.BotTokenRef = ptr("")
	must(t, r.Upsert(ctx, n))
	v, e = r.Get(ctx, "ws", channelmodel.Slack)
	must(t, e)
	if v.HasBotToken {
		t.Fatal("empty opaque ref must clear presence", v)
	}
	// Source parse accepts nonzero booleans, while startup enabled query is =1.
	_, e = s.Writer.Exec(`UPDATE workspace_integrations SET enabled=2,open_to_all=-1,agent_reply=3 WHERE workspace_id='ws' AND channel='slack'`)
	must(t, e)
	v, e = r.Get(ctx, "ws", channelmodel.Slack)
	must(t, e)
	if !v.Enabled || !v.OpenToAll || !v.AgentReply {
		t.Fatal(v)
	}
	enabled, e := r.ListAllEnabled(ctx)
	must(t, e)
	if len(enabled) != 0 {
		t.Fatal(enabled)
	}
}
func TestSourceIntegrationListOrderDeleteAndFailureLabels(t *testing.T) {
	r, _, s := fixture(t)
	ctx := context.Background()
	for _, c := range []channelmodel.Channel{channelmodel.Webhook, channelmodel.Telegram, channelmodel.Slack} {
		must(t, r.Upsert(ctx, IntegrationInput{WorkspaceID: "ws", Channel: c, Enabled: true}))
	}
	list, e := r.List(ctx, "ws")
	must(t, e)
	if len(list) != 3 || list[0].Channel != channelmodel.Slack || list[1].Channel != channelmodel.Telegram || list[2].Channel != channelmodel.Webhook {
		t.Fatal(list)
	}
	enabled, e := r.ListAllEnabled(ctx)
	must(t, e)
	if len(enabled) != 3 {
		t.Fatal(enabled)
	}
	must(t, r.Delete(ctx, "ws", channelmodel.Telegram))
	must(t, r.Delete(ctx, "ws", channelmodel.Telegram))
	list, e = r.List(ctx, "ws")
	must(t, e)
	if len(list) != 2 {
		t.Fatal(list)
	}
	must(t, r.SetOpenToAll(ctx, "missing", channelmodel.Slack, true))
	s.Close()
	_, e = r.Get(ctx, "ws", channelmodel.Slack)
	var v core.Error
	if !errors.As(e, &v) || v.Kind != core.Internal {
		t.Fatal(e)
	}
}
func TestSourceEmailSenderMissingAndMetadataRoundTripWithoutPassword(t *testing.T) {
	_, r, s := fixture(t)
	ctx := context.Background()
	v, e := r.Get(ctx, "owner")
	must(t, e)
	if v != nil {
		t.Fatal(v)
	}
	must(t, r.Upsert(ctx, "owner", "private@gmail.com", "opaque-email-reference"))
	v, e = r.Get(ctx, "owner")
	must(t, e)
	if v == nil || v.UserID != "owner" || v.GmailAddress != "private@gmail.com" || v.SecretRef != "opaque-email-reference" || v.VerifiedAt != nil {
		t.Fatal(v)
	}
	at, e := chronotime.ParseRFC3339("2026-01-02T03:04:05.987654321Z")
	must(t, e)
	must(t, r.SetVerified(ctx, "owner", at))
	v, e = r.Get(ctx, "owner")
	must(t, e)
	if v.VerifiedAt == nil || v.VerifiedAt.Unix() != at.Unix() || v.VerifiedAt.Nanosecond() != 0 {
		t.Fatal(v)
	}
	must(t, r.Upsert(ctx, "owner", "different@gmail.com", "different-reference"))
	v, e = r.Get(ctx, "owner")
	must(t, e)
	if v.VerifiedAt != nil || v.GmailAddress != "different@gmail.com" {
		t.Fatal(v)
	}
	must(t, r.SetVerified(ctx, "missing", at))
	_, e = s.Writer.Exec(`UPDATE email_senders SET verified_at=9223372036854775807 WHERE user_id='owner'`)
	must(t, e)
	v, e = r.Get(ctx, "owner")
	must(t, e)
	if v.VerifiedAt != nil {
		t.Fatal("source invalid timestamp is None", v)
	}
}
