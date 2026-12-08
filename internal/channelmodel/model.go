// Package channelmodel contains the source messaging-channel domain without
// adapters, database ownership or background work.
package channelmodel

import (
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

type Channel string

const (
	Slack    Channel = "slack"
	Telegram Channel = "telegram"
	Webhook  Channel = "webhook"
)

func ParseChannel(s string) (Channel, bool) {
	v := Channel(s)
	switch v {
	case Slack, Telegram, Webhook:
		return v, true
	}
	return "", false
}
func (v Channel) MarshalJSON() ([]byte, error) {
	if _, ok := ParseChannel(string(v)); !ok {
		return nil, fmt.Errorf("invalid Channel %q", v)
	}
	return json.Marshal(string(v))
}
func (v *Channel) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{"slack", "telegram", "webhook"})
	if e != nil {
		return e
	}
	*v = Channel(s)
	return nil
}

type Integration struct {
	WorkspaceID       string          `json:"workspace_id"`
	Channel           Channel         `json:"channel"`
	Enabled           bool            `json:"enabled"`
	AllowedUsers      string          `json:"allowed_users"`
	OpenToAll         bool            `json:"open_to_all"`
	AgentReply        bool            `json:"agent_reply"`
	ReplyInstructions string          `json:"reply_instructions"`
	ChannelID         string          `json:"channel_id"`
	PreferredCLI      string          `json:"preferred_cli"`
	HasBotToken       bool            `json:"has_bot_token"`
	HasAppToken       bool            `json:"has_app_token"`
	UpdatedAt         chronotime.Time `json:"updated_at"`
}

func (v *Integration) UnmarshalJSON(raw []byte) error {
	fields := []serdejson.Field{
		{Name: "workspace_id", Kind: serdejson.String, Required: true},
		{Name: "channel", Kind: serdejson.Enum, Variants: []string{"slack", "telegram", "webhook"}, Required: true},
		{Name: "enabled", Kind: serdejson.Bool, Required: true},
		{Name: "allowed_users", Kind: serdejson.String, Required: true},
		{Name: "open_to_all", Kind: serdejson.Bool, Default: true},
		{Name: "agent_reply", Kind: serdejson.Bool, Required: true},
		{Name: "reply_instructions", Kind: serdejson.String, Required: true},
		{Name: "channel_id", Kind: serdejson.String, Required: true},
		{Name: "preferred_cli", Kind: serdejson.String, Required: true},
		{Name: "has_bot_token", Kind: serdejson.Bool, Required: true},
		{Name: "has_app_token", Kind: serdejson.Bool, Required: true},
		{Name: "updated_at", Kind: serdejson.String, Required: true},
	}
	m, e := serdejson.Parse(raw, serdejson.Schema{Name: "Integration", Fields: fields})
	if e != nil {
		return errors.New(e.Plain())
	}
	normalized, err := json.Marshal(m)
	if err != nil {
		return err
	}
	type plain Integration
	var next plain
	if err = json.Unmarshal(normalized, &next); err != nil {
		return err
	}
	*v = Integration(next)
	return nil
}
