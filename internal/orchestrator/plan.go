package orchestrator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
	"strings"
)

type ActionKind string

const (
	SpawnSessions  ActionKind = "spawn_sessions"
	Broadcast      ActionKind = "broadcast"
	OpenConnection ActionKind = "open_connection"
	RunCommand     ActionKind = "run_command"
)

type Action struct {
	Kind         ActionKind
	Provider     string
	Count        uint8
	Text         string
	ConnectionID string
	SessionID    string
}
type ActionPlan []Action

type SessionContext struct{ ID, Provider, Title, Status string }
type ConnectionContext struct{ ID, Name, Kind string }
type Context struct {
	Sessions           []SessionContext
	Connections        []ConnectionContext
	CWD                string
	DefaultProvider    string
	AvailableProviders []string
}

func (c Context) AllowedProviders() []string {
	if len(c.AvailableProviders) > 0 {
		return append([]string{}, c.AvailableProviders...)
	}
	return []string{"claude", "codex", "agy", "shell"}
}

type OrchestrateRequest struct {
	Text             string  `json:"text"`
	Optimize         bool    `json:"optimize"`
	AIFallback       bool    `json:"ai_fallback"`
	FocusedSessionID *string `json:"focused_session_id"`
}
type OrchestrateResponse struct {
	Plan          ActionPlan `json:"plan"`
	OptimizedText *string    `json:"optimized_text"`
}
type ExecutePlanRequest struct {
	Plan ActionPlan `json:"plan"`
}

func (a *Action) UnmarshalJSON(raw []byte) error {
	out, e := ParseAction(raw)
	if e != nil {
		return e
	}
	*a = out
	return nil
}
func decodeActionPrefix(raw []byte) (int, *serdejson.Error) {
	_, n, e := parseActionPrefix(raw)
	return n, e
}
func (p *ActionPlan) UnmarshalJSON(raw []byte) error {
	out, e := ParseActionPlan(raw)
	if e != nil {
		return e
	}
	*p = out
	return nil
}
func parseActionPrefix(raw []byte) (Action, int, *serdejson.Error) {
	tag := serdejson.Field{Name: "action", Kind: serdejson.VariantIdentifier, Required: true, Variants: []string{string(SpawnSessions), string(Broadcast), string(OpenConnection), string(RunCommand)}}
	tagSchema := serdejson.Schema{Name: "Action", Fields: []serdejson.Field{tag}, StrictUnknown: true}
	body := bytes.TrimSpace(raw)
	sequence := len(body) > 0 && body[0] == '['
	var fields map[string]json.RawMessage
	var payload []byte
	consumed := 0
	if sequence {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		_, _ = decoder.Token()
		if !decoder.More() {
			_, n, e := serdejson.DecodePrefix(raw, tagSchema)
			if e != nil && e.Category == serdejson.Data && strings.HasPrefix(e.Message, "invalid length 0, expected struct Action") {
				copied := *e
				copied.Message = "missing field `action`"
				e = &copied
			}
			return Action{}, n, e
		}
		var first json.RawMessage
		if err := decoder.Decode(&first); err != nil {
			_, n, e := serdejson.DecodePrefix(raw, tagSchema)
			return Action{}, n, e
		}
		tagRaw := append(append([]byte{}, raw[:decoder.InputOffset()]...), ']')
		var e *serdejson.Error
		fields, _, e = serdejson.DecodePrefix(tagRaw, tagSchema)
		if e != nil {
			return Action{}, int(decoder.InputOffset()), e
		}
		// Capture only this sequence, not its containing array's remaining bytes.
		whole := json.NewDecoder(bytes.NewReader(raw))
		var captured json.RawMessage
		if err := whole.Decode(&captured); err != nil {
			_, source := serdejson.ParseValue(raw)
			e, _ := source.(*serdejson.Error)
			return Action{}, int(whole.InputOffset()), e
		}
		consumed = int(whole.InputOffset())
		if _, err := serdejson.ParseValue(raw[:consumed]); err != nil {
			e, _ := err.(*serdejson.Error)
			return Action{}, consumed, e
		}
		var items []json.RawMessage
		_ = json.Unmarshal(captured, &items)
		payload, _ = json.Marshal(items[1:])
	} else {
		var e *serdejson.Error
		fields, consumed, e = serdejson.DecodePrefix(raw, tagSchema)
		if e != nil {
			if len(body) > 0 && body[0] != '{' {
				copied := *e
				copied.Message = strings.Replace(copied.Message, "expected struct Action", "expected internally tagged enum Action", 1)
				e = &copied
			}
			return Action{}, consumed, e
		}
		decoder := json.NewDecoder(bytes.NewReader(raw[:consumed]))
		_, _ = decoder.Token()
		var buf bytes.Buffer
		buf.WriteByte('{')
		count := 0
		for decoder.More() {
			key, _ := decoder.Token()
			var value json.RawMessage
			_ = decoder.Decode(&value)
			name := key.(string)
			if name == "action" {
				continue
			}
			if count > 0 {
				buf.WriteByte(',')
			}
			count++
			encoded, _ := json.Marshal(name)
			buf.Write(encoded)
			buf.WriteByte(':')
			buf.Write(value)
		}
		buf.WriteByte('}')
		payload = buf.Bytes()
	}
	var kind ActionKind
	_ = json.Unmarshal(fields["action"], &kind)
	schema := serdejson.Schema{}
	field := func(name string, kind serdejson.Kind) {
		schema.Fields = append(schema.Fields, serdejson.Field{Name: name, Kind: kind, Required: true})
	}
	switch kind {
	case SpawnSessions:
		schema.Name = "variant Action::SpawnSessions"
		field("provider", serdejson.String)
		field("count", serdejson.Uint8)
	case Broadcast:
		schema.Name = "variant Action::Broadcast"
		field("text", serdejson.String)
	case OpenConnection:
		schema.Name = "variant Action::OpenConnection"
		field("connection_id", serdejson.String)
	case RunCommand:
		schema.Name = "variant Action::RunCommand"
		field("session_id", serdejson.String)
		field("text", serdejson.String)
	}
	fields, e := serdejson.ParseContent(payload, schema)
	if e != nil {
		return Action{}, consumed, e
	}
	out := Action{Kind: kind}
	for _, f := range []struct {
		name string
		dst  any
	}{{"provider", &out.Provider}, {"count", &out.Count}, {"text", &out.Text}, {"connection_id", &out.ConnectionID}, {"session_id", &out.SessionID}} {
		if value, ok := fields[f.name]; ok {
			_ = json.Unmarshal(value, f.dst)
		}
	}
	return out, consumed, nil
}
func (a Action) MarshalJSON() ([]byte, error) {
	switch a.Kind {
	case SpawnSessions:
		return json.Marshal(struct {
			Action   ActionKind `json:"action"`
			Provider string     `json:"provider"`
			Count    uint8      `json:"count"`
		}{a.Kind, a.Provider, a.Count})
	case Broadcast:
		return json.Marshal(struct {
			Action ActionKind `json:"action"`
			Text   string     `json:"text"`
		}{a.Kind, a.Text})
	case OpenConnection:
		return json.Marshal(struct {
			Action       ActionKind `json:"action"`
			ConnectionID string     `json:"connection_id"`
		}{a.Kind, a.ConnectionID})
	case RunCommand:
		return json.Marshal(struct {
			Action    ActionKind `json:"action"`
			SessionID string     `json:"session_id"`
			Text      string     `json:"text"`
		}{a.Kind, a.SessionID, a.Text})
	default:
		return nil, fmt.Errorf("unknown action %q", a.Kind)
	}
}
