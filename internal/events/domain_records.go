// Wire-domain records referenced by the source event enum.
package events

import (
	"otto/internal/chronotime"
)

// NotificationRecord mirrors domain::Notice for event payloads.
type NotificationRecord struct {
	ID        string          `json:"id"`
	CreatedAt chronotime.Time `json:"created_at"`
	Read      bool            `json:"read"`
	Kind      NoticeKind      `json:"kind"`
	Severity  NoticeSeverity  `json:"severity"`
	Title     string          `json:"title"`
	Body      string          `json:"body"`
	SourceKey *string         `json:"source_key"`
	Action    *NoticeAction   `json:"action"`
}

func (e NotificationRecord) clone() NotificationRecord {
	e.SourceKey = clonePointer(e.SourceKey)
	if e.Action != nil {
		action := e.Action.clone()
		e.Action = &action
	}
	return e
}
func (e *NotificationRecord) UnmarshalJSON(raw []byte) error {
	type payload NotificationRecord
	value := payload{}
	if err := decodeRecord(raw, &value, []string{"id", "created_at", "read", "kind", "severity", "title", "body"}, []string{"id", "created_at", "read", "kind", "severity", "title", "body"}); err != nil {
		return err
	}
	*e = NotificationRecord(value)
	return nil
}
