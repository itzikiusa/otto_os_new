package channelmodel

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceChannelParseAndWire(t *testing.T) {
	for _, s := range []string{"slack", "telegram", "webhook"} {
		v, ok := ParseChannel(s)
		if !ok || string(v) != s {
			t.Fatal(s, v, ok)
		}
		b, e := json.Marshal(v)
		if e != nil || string(b) != `"`+s+`"` {
			t.Fatal(string(b), e)
		}
		var decoded Channel
		if e = json.Unmarshal([]byte(`{"`+s+`":null}`), &decoded); e != nil || decoded != v {
			t.Fatal(decoded, e)
		}
	}
	for _, s := range []string{"", "Slack", " slack", "email"} {
		if _, ok := ParseChannel(s); ok {
			t.Fatal(s)
		}
	}
	var v Channel
	if json.Unmarshal([]byte(`"email"`), &v) == nil {
		t.Fatal("unknown enum")
	}
}
func TestSourceIntegrationDTORequiredDefaultAndUnknownCase(t *testing.T) {
	raw := `{"workspace_id":"ws","channel":"slack","enabled":true,"allowed_users":"","agent_reply":false,"reply_instructions":"","channel_id":"C1","preferred_cli":"","has_bot_token":true,"has_app_token":false,"updated_at":"2026-01-01T00:00:00Z","Enabled":false}`
	var v Integration
	if e := json.Unmarshal([]byte(raw), &v); e != nil {
		t.Fatal(e)
	}
	if !v.Enabled || v.OpenToAll {
		t.Fatal(v)
	}
	b, e := json.Marshal(v)
	if e != nil || strings.Contains(string(b), "token_ref") || !strings.Contains(string(b), `"open_to_all":false`) {
		t.Fatal(string(b), e)
	}
	for _, s := range []string{`{}`, strings.Replace(raw, `"enabled":true`, `"enabled":true,"enabled":false`, 1), strings.Replace(raw, `"allowed_users":""`, `"allowed_users":null`, 1)} {
		if e := json.Unmarshal([]byte(s), &v); e == nil {
			t.Fatal(s)
		}
	}
}

func TestSourceIntegrationMissingFieldsFollowDeclarationOrder(t *testing.T) {
	var v Integration
	e := json.Unmarshal([]byte(`{"workspace_id":"ws"}`), &v)
	if e == nil || !strings.Contains(e.Error(), "missing field `channel`") {
		t.Fatal(e)
	}
}
