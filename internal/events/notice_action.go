package events

import (
	"encoding/json"
	"fmt"
)

// NoticeAction is the source's closed, tagged notice-action union. Fields are
// emitted only for the selected action, preserving its per-variant schema.
type NoticeAction struct {
	Kind                          NoticeActionKind
	URL, SessionID, Target, Route string
	WorkspaceID                   *string
}
type NoticeActionKind string

const (
	NoticeActionOpenURL     NoticeActionKind = "open_url"
	NoticeActionOpenSession NoticeActionKind = "open_session"
	NoticeActionReauth      NoticeActionKind = "reauth"
	NoticeActionOpenRoute   NoticeActionKind = "open_route"
)

func (e NoticeAction) clone() NoticeAction { e.WorkspaceID = clonePointer(e.WorkspaceID); return e }
func (e NoticeAction) MarshalJSON() ([]byte, error) {
	switch e.Kind {
	case NoticeActionOpenURL:
		return marshalTagged(string(e.Kind), struct {
			URL string `json:"url"`
		}{e.URL})
	case NoticeActionOpenSession:
		return marshalTagged(string(e.Kind), struct {
			SessionID string `json:"session_id"`
		}{e.SessionID})
	case NoticeActionReauth:
		return marshalTagged(string(e.Kind), struct {
			Target string `json:"target"`
		}{e.Target})
	case NoticeActionOpenRoute:
		return marshalTagged(string(e.Kind), struct {
			Route       string  `json:"route"`
			WorkspaceID *string `json:"workspace_id,omitempty"`
		}{e.Route, e.WorkspaceID})
	default:
		return nil, fmt.Errorf("unknown notice action %q", e.Kind)
	}
}
func (e *NoticeAction) UnmarshalJSON(raw []byte) error {
	fields, err := objectFields(raw)
	if err != nil {
		return err
	}
	var kind NoticeActionKind
	if err := json.Unmarshal(fields["type"], &kind); err != nil {
		return err
	}
	var required []string
	switch kind {
	case NoticeActionOpenURL:
		required = []string{"url"}
	case NoticeActionOpenSession:
		required = []string{"session_id"}
	case NoticeActionReauth:
		required = []string{"target"}
	case NoticeActionOpenRoute:
		required = []string{"route"}
	default:
		return fmt.Errorf("unknown notice action %q", kind)
	}
	if err := validateFields(fields, required, required); err != nil {
		return err
	}
	var value struct {
		URL         string  `json:"url"`
		SessionID   string  `json:"session_id"`
		Target      string  `json:"target"`
		Route       string  `json:"route"`
		WorkspaceID *string `json:"workspace_id"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*e = NoticeAction{Kind: kind, URL: value.URL, SessionID: value.SessionID, Target: value.Target, Route: value.Route, WorkspaceID: value.WorkspaceID}
	return nil
}
