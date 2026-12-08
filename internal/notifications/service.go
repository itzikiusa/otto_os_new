package notifications

import (
	"context"
	"fmt"
	"otto/internal/events"
)

// Service borrows the real repository and bus. There are no background tasks or
// external delivery hooks. Persist-before-publish and best-effort send match source.
type Service struct {
	repo   *Repo
	events *events.Bus
}

func NewService(repo *Repo, bus *events.Bus) (*Service, error) {
	if repo == nil || bus == nil {
		return nil, fmt.Errorf("notifications: repository and event bus are required")
	}
	return &Service{repo, bus}, nil
}
func (s *Service) Repo() *Repo { return s.repo }
func (s *Service) Create(ctx context.Context, n NewNotice) (Notice, error) {
	var owner *string
	if n.UserID != nil {
		v := *n.UserID
		owner = &v
	}
	notice, e := s.repo.Create(ctx, n)
	if e != nil {
		return notice, e
	}
	_, _ = s.events.Publish(events.Notification{Notice: events.NotificationRecord{ID: notice.ID, CreatedAt: notice.CreatedAt, Read: notice.Read, Kind: notice.Kind, Severity: notice.Severity, Title: notice.Title, Body: notice.Body, SourceKey: notice.SourceKey, Action: notice.Action}, UserID: owner})
	return notice, nil
}
