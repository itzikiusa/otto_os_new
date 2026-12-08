package events

import (
	"fmt"
	"strconv"
)

// SessionControlChanged invalidates the existing authorized snapshot readers.
// It contains no native request, prompt, answer, path or item payload.
type SessionControlChanged struct {
	SessionID   string `json:"session_id"`
	WorkspaceID string `json:"workspace_id"`
	Epoch       string `json:"epoch"`
	Revision    string `json:"revision"`
}

func (e SessionControlChanged) TypeName() string  { return "session_control_changed" }
func (e SessionControlChanged) IsStreaming() bool { return false }
func (e SessionControlChanged) Clone() Event      { return e }
func (e SessionControlChanged) MarshalJSON() ([]byte, error) {
	type payload SessionControlChanged
	return marshalTagged(e.TypeName(), payload(e))
}

func nativeDecimal(value string) bool {
	if value == "" || len(value) > 20 {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	_, err := strconv.ParseUint(value, 10, 64)
	return err == nil
}
func validateNativeEvent(event Event) error {
	switch e := event.(type) {
	case *SessionControlChanged:
		if e.SessionID == "" || e.WorkspaceID == "" || !nativeDecimal(e.Epoch) || !nativeDecimal(e.Revision) {
			return fmt.Errorf("native control requires session/workspace and decimal uint64 epoch/revision strings")
		}
	case *SessionAttention:
		if e.NoticeID == nil && e.Epoch == nil && e.Revision == nil {
			return nil
		}
		if e.NoticeID == nil || len(*e.NoticeID) == 0 || len(*e.NoticeID) > 256 {
			return fmt.Errorf("native attention requires a bounded opaque notice identity")
		}
		if (e.Epoch == nil) != (e.Revision == nil) {
			return fmt.Errorf("native attention order requires both epoch and revision")
		}
		if e.Epoch != nil && (!nativeDecimal(*e.Epoch) || !nativeDecimal(*e.Revision)) {
			return fmt.Errorf("native attention order must use decimal uint64 strings")
		}
	}
	return nil
}
