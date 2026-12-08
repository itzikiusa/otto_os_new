package events

import "encoding/json"

// AgentRuntimeEvent carries a committed structured Thread event. Its grant
// subject is the stored Thread owner, independent of the human who acted.
type AgentRuntimeEvent struct {
	WorkspaceID string          `json:"workspace_id"`
	SessionID   string          `json:"session_id"`
	OwnerID     string          `json:"owner_id"`
	Event       json.RawMessage `json:"event"`
}

func (e AgentRuntimeEvent) TypeName() string  { return "agent_runtime_event" }
func (e AgentRuntimeEvent) IsStreaming() bool { return false }
func (e AgentRuntimeEvent) Clone() Event {
	e.Event = append(json.RawMessage(nil), e.Event...)
	return e
}
func (e AgentRuntimeEvent) MarshalJSON() ([]byte, error) {
	type payload AgentRuntimeEvent
	return json.Marshal(struct {
		Type string `json:"type"`
		payload
	}{Type: e.TypeName(), payload: payload(e)})
}
