package sessionmanager

import (
	"context"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/state"
)

// ActivityRepository borrows the exact activity tracker configured on this
// manager. A manager without activity keeps the source optional nil state.
func (m *Manager) ActivityRepository() *activityrepo.Repo {
	if m == nil {
		return nil
	}
	return m.options.Activity
}

// AppendActivityTrail is the source ActivityService append-and-broadcast path.
// Authorization stays at the HTTP boundary; cancellation and errors remain on
// the admitted caller rather than creating an unowned background task.
func (m *Manager) AppendActivityTrail(ctx context.Context, in activityrepo.NewTrail) (activitymodel.TrailEvent, error) {
	if m == nil || m.options.Activity == nil {
		return activitymodel.TrailEvent{}, core.Error{Kind: core.Internal, Detail: "activity unavailable"}
	}
	event, e := m.options.Activity.AppendTrail(ctx, in)
	if e == nil {
		m.publish(events.TrailAppended{WorkspaceID: in.WorkspaceID, SessionID: in.SessionID, Event: event})
	}
	return event, e
}

// UsesStore and UsesEvents are immutable composition checks, not liveness or
// authorization claims. The activity service borrows this exact manager.
func (m *Manager) UsesStore(s *state.Store) bool {
	return m != nil && m.repo != nil && s != nil && m.repo.Pool() == s && s.Reader != nil && s.Writer != nil
}
func (m *Manager) UsesEvents(bus *events.Bus) bool {
	return m != nil && m.repo != nil && m.repo.Pool() != nil && m.repo.Pool().Reader != nil && m.repo.Pool().Writer != nil && bus != nil && m.events == bus
}
func (m *Manager) ReplaceActivityTasks(ctx context.Context, sid, wid string, tasks []activityrepo.NewTask) ([]activitymodel.AgentTask, error) {
	if m == nil || m.options.Activity == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "activity unavailable"}
	}
	rows, e := m.options.Activity.ReplaceTasks(ctx, sid, wid, tasks)
	if e == nil {
		m.publish(events.TasksUpdated{WorkspaceID: wid, SessionID: sid, Tasks: rows})
	}
	return rows, e
}
func (m *Manager) UpsertActivityTask(ctx context.Context, sid, wid, ext string, title *string, status *activitymodel.TaskStatus) ([]activitymodel.AgentTask, error) {
	if m == nil || m.options.Activity == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "activity unavailable"}
	}
	rows, e := m.options.Activity.UpsertTask(ctx, sid, wid, ext, title, status)
	if e == nil {
		m.publish(events.TasksUpdated{WorkspaceID: wid, SessionID: sid, Tasks: rows})
	}
	return rows, e
}
