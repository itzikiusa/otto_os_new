package channelshttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/workspaces"
	"strings"
)

var upsertSchema = httpjson.Schema{Name: "UpsertIntegrationReq", Fields: []httpjson.Field{
	{Name: "enabled", Kind: httpjson.Bool, Required: true}, {Name: "bot_token", Kind: httpjson.String, Nullable: true}, {Name: "app_token", Kind: httpjson.String, Nullable: true}, {Name: "allowed_users", Kind: httpjson.String, Required: true}, {Name: "open_to_all", Kind: httpjson.Bool, Nullable: true, Default: true}, {Name: "agent_reply", Kind: httpjson.Bool, Required: true}, {Name: "reply_instructions", Kind: httpjson.String, Required: true}, {Name: "channel_id", Kind: httpjson.String, Required: true}, {Name: "preferred_cli", Kind: httpjson.String, Default: true},
}}

func owner(ctx context.Context, u identity.User) error {
	if auth.RootAuthority(ctx, u) {
		return nil
	}
	return forbidden("only the owner can configure a channel bridge: its sessions run as the owner")
}
func (h *Handler) handle(w http.ResponseWriter, r *http.Request, a auth.Context, rt route) {
	var fields map[string]json.RawMessage
	if rt.kind == "integration" && r.Method == "PUT" {
		var ok bool
		fields, ok = httpjson.Decode(w, r, upsertSchema)
		if !ok {
			return
		}
	}
	role := auth.Editor
	if rt.kind == "list" || rt.kind == "status" {
		role = auth.Viewer
	}
	if e := h.o.Roles.Check(r.Context(), a.EffectiveUser, rt.ws, role); e != nil {
		problem(w, r, e)
		return
	}
	if rt.kind == "list" {
		v, e := h.repo.List(r.Context(), rt.ws)
		if e != nil {
			problem(w, r, e)
		} else {
			write(w, r, 200, v)
		}
		return
	}
	if rt.kind == "status" {
		write(w, r, 200, h.o.Health.Snapshot(rt.ws))
		return
	}
	if rt.kind == "seed" {
		if e := owner(r.Context(), a.EffectiveUser); e != nil {
			problem(w, r, e)
			return
		}
		v, e := channels.SeedFromLoom(r.Context(), channels.SeedOptions{Store: h.o.Store, Secrets: h.o.Secrets, WorkspaceID: rt.ws, Home: h.o.Home, LoomEnv: h.o.LoomEnv})
		if e != nil {
			problem(w, r, e)
		} else {
			write(w, r, 200, v)
		}
		return
	}
	if rt.kind == "directory" {
		token, ok, e := h.o.Secrets.Get("chan-bot-" + rt.ws + "-slack")
		if e != nil || !ok || strings.TrimSpace(token) == "" {
			missing := "Save a Slack bot token first."
			write(w, r, 200, channels.SlackDirectory{Users: []channels.DirUser{}, Channels: []channels.DirChannel{}, UsersError: &missing, ChannelsError: &missing})
			return
		}
		write(w, r, 200, h.o.Directory.Lookup(r.Context(), token, refreshRequested(r.URL.RawQuery)))
		return
	}
	if rt.kind == "integration" && r.Method == "PUT" {
		if e := owner(r.Context(), a.EffectiveUser); e != nil {
			problem(w, r, e)
			return
		}
	}
	c, ok := channelmodel.ParseChannel(rt.channel)
	if !ok {
		problem(w, r, invalid("unknown channel '"+rt.channel+"'"))
		return
	}
	if rt.kind == "test" {
		h.test(w, r, rt.ws, c)
		return
	}
	if r.Method == "DELETE" {
		if refs, e := h.repo.GetRefs(r.Context(), rt.ws, c); e == nil && refs != nil {
			for _, ref := range []*string{refs.BotToken, refs.AppToken} {
				if ref != nil {
					_ = h.o.Secrets.Delete(*ref)
				}
			}
		}
		if e := h.repo.Delete(r.Context(), rt.ws, c); e != nil {
			problem(w, r, e)
		} else {
			w.WriteHeader(204)
		}
		return
	}
	enabled := *httpjson.BoolField(fields, "enabled")
	bot, app := httpjson.StringField(fields, "bot_token"), httpjson.StringField(fields, "app_token")
	if enabled && c != channelmodel.Webhook {
		incoming := bot
		if c == channelmodel.Slack {
			incoming = app
		}
		token := ""
		if incoming != nil {
			token = strings.TrimSpace(*incoming)
		}
		if token == "" {
			if ref := listenerTokenRef(rt.ws, c); ref != "" {
				v, ok, e := h.o.Secrets.Get(ref)
				if e == nil && ok {
					token = v
				}
			}
		}
		if token != "" {
			if e := h.ensureUnique(r.Context(), rt.ws, c, token); e != nil {
				problem(w, r, e)
				return
			}
		}
	}
	var botRef, appRef *string
	for _, part := range []struct {
		token  *string
		ref    **string
		prefix string
	}{{bot, &botRef, "chan-bot-"}, {app, &appRef, "chan-app-"}} {
		if part.token != nil && strings.TrimSpace(*part.token) != "" {
			ref := part.prefix + rt.ws + "-" + string(c)
			if e := h.o.Secrets.Put(ref, *part.token); e != nil {
				problem(w, r, e)
				return
			}
			*part.ref = &ref
		}
	}
	str := func(key string) string {
		v := httpjson.StringField(fields, key)
		if v == nil {
			return ""
		}
		return *v
	}
	e := h.repo.Upsert(r.Context(), channelsrepo.IntegrationInput{WorkspaceID: rt.ws, Channel: c, Enabled: enabled, BotTokenRef: botRef, AppTokenRef: appRef, AllowedUsers: str("allowed_users"), AgentReply: *httpjson.BoolField(fields, "agent_reply"), ReplyInstructions: str("reply_instructions"), ChannelID: str("channel_id"), PreferredCLI: str("preferred_cli")})
	if e == nil {
		if open := httpjson.BoolField(fields, "open_to_all"); open != nil {
			e = h.repo.SetOpenToAll(r.Context(), rt.ws, c, *open)
		}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.repo.Get(r.Context(), rt.ws, c)
	if e == nil && v == nil {
		e = core.Error{Kind: core.Internal, Detail: "integration not found after upsert"}
	}
	if e != nil {
		problem(w, r, e)
	} else {
		write(w, r, 200, v)
	}
}
func listenerTokenRef(ws string, c channelmodel.Channel) string {
	switch c {
	case channelmodel.Slack:
		return "chan-app-" + ws + "-slack"
	case channelmodel.Telegram:
		return "chan-bot-" + ws + "-telegram"
	}
	return ""
}
func workspaceListeningWith(enabled []channelmodel.Integration, ws string, c channelmodel.Channel, token string, secret func(string) (string, bool)) string {
	for _, i := range enabled {
		if i.Channel == c && i.WorkspaceID != ws {
			if v, ok := secret(listenerTokenRef(i.WorkspaceID, c)); ok && v == token {
				return i.WorkspaceID
			}
		}
	}
	return ""
}
func (h *Handler) ensureUnique(ctx context.Context, ws string, c channelmodel.Channel, token string) error {
	enabled, e := h.repo.ListAllEnabled(ctx)
	if e != nil {
		return e
	}
	tokens := map[string]*string{}
	for _, i := range enabled {
		if i.Channel != c || i.WorkspaceID == ws {
			continue
		}
		ref := listenerTokenRef(i.WorkspaceID, c)
		if ref == "" {
			continue
		}
		if _, ok := tokens[ref]; !ok {
			v, ok, e := h.o.Secrets.Get(ref)
			tokens[ref] = nil
			if e == nil && ok {
				tokens[ref] = &v
			}
		}
	}
	other := workspaceListeningWith(enabled, ws, c, token, func(ref string) (string, bool) {
		v := tokens[ref]
		if v == nil {
			return "", false
		}
		return *v, true
	})
	if other == "" {
		return nil
	}
	name := other
	if ws, e := workspaces.New(h.o.Store).Get(ctx, other); e == nil {
		name = ws.Name
	}
	what := "bot token"
	if c == channelmodel.Slack {
		what = "Slack app token"
	}
	return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("this %s is already used by the enabled %s integration of workspace '%s'. One bot can only feed one workspace — the platform delivers each message to just one of its connections, so both workspaces would receive a random share. Disable that integration first, or create a separate %s app/bot for this workspace.", what, c, name, c)}
}

type testResponse struct {
	OK    bool    `json:"ok"`
	Error *string `json:"error,omitempty"`
}

func (h *Handler) test(w http.ResponseWriter, r *http.Request, ws string, c channelmodel.Channel) {
	i, e := h.repo.Get(r.Context(), ws, c)
	if e != nil {
		problem(w, r, e)
		return
	}
	if i == nil {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: string(c) + " integration"})
		return
	}
	respond := func(e error) {
		v := testResponse{OK: e == nil}
		if e != nil {
			s := e.Error()
			v.Error = &s
		}
		write(w, r, 200, v)
	}
	chat := strings.TrimSpace(i.ChannelID)
	if c == channelmodel.Webhook {
		if chat == "" {
			respond(fmt.Errorf("No callback URL configured — set one in the webhook settings first."))
			return
		}
		a := h.o.Transports.Webhook(&chat)
		_, e = a.SendFormatted(r.Context(), "test", nil, "Otto is connected ✅")
		respond(e)
		return
	}
	if chat == "" {
		respond(fmt.Errorf("No default chat ID configured — set one in the integration settings first."))
		return
	}
	a := h.o.Transports.BuildAdapter(r.Context(), h.o.Secrets, *i)
	if a == nil {
		label := "Telegram"
		if c == channelmodel.Slack {
			label = "Slack"
		}
		respond(fmt.Errorf("%s bot token not set or empty.", label))
		return
	}
	_, e = a.Send(r.Context(), chat, nil, "Otto is connected ✅")
	respond(e)
}

// Source Query<HashMap<String,String>> keeps the last form pair; malformed
// percent bytes in unrelated values do not reject an otherwise valid query.
func refreshRequested(raw string) bool {
	refresh := ""
	for _, pair := range strings.Split(raw, "&") {
		key, value, _ := strings.Cut(pair, "=")
		key, e := url.QueryUnescape(key)
		if e != nil || key != "refresh" {
			continue
		}
		decoded, e := url.QueryUnescape(value)
		if e != nil {
			refresh = ""
		} else {
			refresh = decoded
		}
	}
	return refresh == "1" || refresh == "true"
}
