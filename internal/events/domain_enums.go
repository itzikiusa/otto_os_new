package events

import (
	"encoding/json"
	"fmt"
)

// NoticeKind mirrors domain::NoticeKind.
type NoticeKind string

const (
	NoticeKindCredential NoticeKind = "credential"
	NoticeKindSession    NoticeKind = "session"
	NoticeKindSystem     NoticeKind = "system"
)

func (v NoticeKind) valid() bool {
	switch v {
	case NoticeKindCredential, NoticeKindSession, NoticeKindSystem:
		return true
	}
	return false
}
func (v NoticeKind) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid NoticeKind %q", v)
	}
	return json.Marshal(string(v))
}
func (v *NoticeKind) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := NoticeKind(text)
	if !value.valid() {
		return fmt.Errorf("invalid NoticeKind %q", text)
	}
	*v = value
	return nil
}

// NoticeSeverity mirrors domain::NoticeSeverity.
type NoticeSeverity string

const (
	NoticeSeverityInfo  NoticeSeverity = "info"
	NoticeSeverityWarn  NoticeSeverity = "warn"
	NoticeSeverityError NoticeSeverity = "error"
)

func (v NoticeSeverity) valid() bool {
	switch v {
	case NoticeSeverityInfo, NoticeSeverityWarn, NoticeSeverityError:
		return true
	}
	return false
}
func (v NoticeSeverity) MarshalJSON() ([]byte, error) {
	if !v.valid() {
		return nil, fmt.Errorf("invalid NoticeSeverity %q", v)
	}
	return json.Marshal(string(v))
}
func (v *NoticeSeverity) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	value := NoticeSeverity(text)
	if !value.valid() {
		return fmt.Errorf("invalid NoticeSeverity %q", text)
	}
	*v = value
	return nil
}
