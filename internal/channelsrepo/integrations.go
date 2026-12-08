// Package channelsrepo borrows the selected daemon Store for channel metadata.
// Secret contents belong to the actual secret service, never these rows.
package channelsrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/channelmodel"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type IntegrationsRepo struct{ store *state.Store }

func NewIntegrationsRepo(s *state.Store) *IntegrationsRepo { return &IntegrationsRepo{s} }

type IntegrationRefs struct{ BotToken, AppToken *string }
type IntegrationInput struct {
	WorkspaceID                                string
	Channel                                    channelmodel.Channel
	Enabled                                    bool
	BotTokenRef, AppTokenRef                   *string
	AllowedUsers                               string
	AgentReply                                 bool
	ReplyInstructions, ChannelID, PreferredCLI string
}
type rowScanner interface{ Scan(...any) error }
type integrationRow struct {
	public channelmodel.Integration
	refs   IntegrationRefs
}

const integrationColumns = "workspace_id,channel,enabled,bot_token_ref,app_token_ref,allowed_users,open_to_all,agent_reply,reply_instructions,channel_id,preferred_cli,updated_at"

func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	var c core.Error
	if errors.As(e, &c) {
		return e
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func scanIntegration(row rowScanner) (v integrationRow, e error) {
	var channel, updated string
	var enabled, open, reply int64
	e = row.Scan(&v.public.WorkspaceID, &channel, &enabled, &v.refs.BotToken, &v.refs.AppToken, &v.public.AllowedUsers, &open, &reply, &v.public.ReplyInstructions, &v.public.ChannelID, &v.public.PreferredCLI, &updated)
	if e != nil {
		return
	}
	c, ok := channelmodel.ParseChannel(channel)
	if !ok {
		return v, core.Error{Kind: core.Internal, Detail: "unknown channel '" + channel + "'"}
	}
	v.public.Channel = c
	v.public.Enabled = enabled != 0
	v.public.OpenToAll = open != 0
	v.public.AgentReply = reply != 0
	v.public.HasBotToken = v.refs.BotToken != nil && *v.refs.BotToken != ""
	v.public.HasAppToken = v.refs.AppToken != nil && *v.refs.AppToken != ""
	v.public.UpdatedAt, e = chronotime.ParseRFC3339(updated)
	if e != nil {
		e = core.Error{Kind: core.Internal, Detail: "bad timestamp '" + updated + "': " + e.Error()}
	}
	return
}
func (r *IntegrationsRepo) getRow(ctx context.Context, ws string, c channelmodel.Channel) (*integrationRow, error) {
	v, e := scanIntegration(r.store.Reader.QueryRowContext(ctx, "SELECT "+integrationColumns+" FROM workspace_integrations WHERE workspace_id=? AND channel=?", ws, string(c)))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("workspace integration row", e)
	}
	return &v, nil
}
func (r *IntegrationsRepo) Get(ctx context.Context, ws string, c channelmodel.Channel) (*channelmodel.Integration, error) {
	v, e := r.getRow(ctx, ws, c)
	if e != nil || v == nil {
		return nil, e
	}
	return &v.public, nil
}
func (r *IntegrationsRepo) GetRefs(ctx context.Context, ws string, c channelmodel.Channel) (*IntegrationRefs, error) {
	v, e := r.getRow(ctx, ws, c)
	if e != nil || v == nil {
		return nil, e
	}
	return &v.refs, nil
}
func (r *IntegrationsRepo) list(ctx context.Context, query, label string, args ...any) ([]channelmodel.Integration, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+integrationColumns+" FROM workspace_integrations "+query, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []channelmodel.Integration{}
	for rows.Next() {
		v, e := scanIntegration(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v.public)
	}
	return out, dbError(label, rows.Err())
}
func (r *IntegrationsRepo) List(ctx context.Context, ws string) ([]channelmodel.Integration, error) {
	return r.list(ctx, "WHERE workspace_id=? ORDER BY channel", "workspace integrations", ws)
}
func (r *IntegrationsRepo) ListAllEnabled(ctx context.Context) ([]channelmodel.Integration, error) {
	return r.list(ctx, "WHERE enabled=1 ORDER BY workspace_id,channel", "list all enabled integrations")
}
func (r *IntegrationsRepo) Upsert(ctx context.Context, n IntegrationInput) error {
	refs, e := r.GetRefs(ctx, n.WorkspaceID, n.Channel)
	if e != nil {
		return e
	}
	bot, app := n.BotTokenRef, n.AppTokenRef
	if refs != nil {
		if bot == nil {
			bot = refs.BotToken
		}
		if app == nil {
			app = refs.AppToken
		}
	}
	now := chronotime.Now().RFC3339()
	_, e = r.store.Writer.ExecContext(ctx, `INSERT INTO workspace_integrations(workspace_id,channel,enabled,bot_token_ref,app_token_ref,allowed_users,agent_reply,reply_instructions,channel_id,preferred_cli,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(workspace_id,channel) DO UPDATE SET enabled=excluded.enabled,bot_token_ref=excluded.bot_token_ref,app_token_ref=excluded.app_token_ref,allowed_users=excluded.allowed_users,agent_reply=excluded.agent_reply,reply_instructions=excluded.reply_instructions,channel_id=excluded.channel_id,preferred_cli=excluded.preferred_cli,updated_at=excluded.updated_at`, n.WorkspaceID, string(n.Channel), n.Enabled, bot, app, n.AllowedUsers, n.AgentReply, n.ReplyInstructions, n.ChannelID, n.PreferredCLI, now, now)
	return dbError("upsert workspace integration", e)
}
func (r *IntegrationsRepo) SetOpenToAll(ctx context.Context, ws string, c channelmodel.Channel, open bool) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE workspace_integrations SET open_to_all=? WHERE workspace_id=? AND channel=?`, open, ws, string(c))
	return dbError("set integration open_to_all", e)
}
func (r *IntegrationsRepo) Delete(ctx context.Context, ws string, c channelmodel.Channel) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM workspace_integrations WHERE workspace_id=? AND channel=?`, ws, string(c))
	return dbError("delete workspace integration", e)
}
