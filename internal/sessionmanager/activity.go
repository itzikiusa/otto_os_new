package sessionmanager

import (
	"context"
	"log/slog"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"strings"
)

func trailClip(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "…"
}
func (m *Manager) recordTrail(id, workspace string, source activitymodel.TrailSource, kind activitymodel.TrailKind, level activitymodel.TrailLevel, summary string) {
	if m.options.Activity == nil {
		return
	}
	m.startActivityTask(func() { m.appendTrail(id, workspace, source, kind, level, summary) })
}

// One owned writer keeps accepted trail work bounded while the shared SQLite
// writer is busy. Saturation backpressures the caller: recording follows real
// input submission, so cancelling that request cannot revoke its history.
const activityQueueCapacity = 64

func (m *Manager) startActivityTask(task func()) {
	m.activityMu.Lock()
	if m.activityClosed {
		m.activityMu.Unlock()
		return
	}
	if m.activityQueue == nil {
		m.activityQueue = make(chan func(), activityQueueCapacity)
		m.activityTasks.Add(1)
		go m.runActivityQueue(m.activityQueue)
	}
	queue := m.activityQueue
	// Register before releasing the closure lock. Permanent shutdown must let
	// even a producer waiting for queue capacity transfer its accepted record.
	m.activityAdmissions.Add(1)
	m.activityMu.Unlock()
	defer m.activityAdmissions.Done()
	queue <- task
}

func (m *Manager) runActivityQueue(queue <-chan func()) {
	defer m.activityTasks.Done()
	for task := range queue {
		task()
	}
}

func (m *Manager) closeActivityTasks() {
	m.activityMu.Lock()
	m.activityClosed = true
	queue := m.activityQueue
	m.activityMu.Unlock()
	m.activityClose.Do(func() {
		// No Add may follow the closed flag. Keep the worker consuming until
		// all previously registered producers finish, then drain and join it.
		m.activityAdmissions.Wait()
		if queue != nil {
			close(queue)
		}
		m.activityTasks.Wait()
	})
}

func (m *Manager) appendTrail(id, workspace string, source activitymodel.TrailSource, kind activitymodel.TrailKind, level activitymodel.TrailLevel, summary string) {
	event, e := m.options.Activity.AppendTrail(context.Background(), activityrepo.NewTrail{SessionID: id, WorkspaceID: workspace, Source: source, Kind: kind, Level: level, Summary: summary})
	if e != nil {
		slog.Warn("record trail", "session", id, "error", e)
		return
	}
	m.publish(events.TrailAppended{SessionID: id, WorkspaceID: workspace, Event: event})
}
func (m *Manager) recordLifecycle(row sessionmodel.Session, summary string) {
	if row.Kind == sessionmodel.Agent {
		m.recordTrail(row.ID, row.WorkspaceID, activitymodel.TrailSourceOtto, activitymodel.TrailKindSession, activitymodel.TrailLevelInfo, summary)
	}
}
func (m *Manager) RecordUserMessage(ctx context.Context, id, text string) {
	m.recordRelayedMessage(ctx, id, activitymodel.TrailSourceUser, nil, text)
}
func (m *Manager) RecordAgentMessage(ctx context.Context, id, from, text string) {
	m.recordRelayedMessage(ctx, id, activitymodel.TrailSourceAgent, &from, text)
}
func (m *Manager) recordRelayedMessage(_ context.Context, id string, source activitymodel.TrailSource, from *string, text string) {
	if m.options.Activity == nil {
		return
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	if from != nil {
		trimmed = "from session " + *from + ": " + trimmed
	}
	summary := trailClip(trimmed, 200)
	m.startActivityTask(func() {
		row, e := m.repo.Get(context.Background(), id)
		if e == nil {
			m.appendTrail(id, row.WorkspaceID, source, activitymodel.TrailKindPrompt, activitymodel.TrailLevelInfo, summary)
		}
	})
}
func (m *Manager) RecordApprovalTrail(id, provider string) {
	if m.options.Activity == nil {
		return
	}
	m.startActivityTask(func() {
		row, e := m.repo.Get(context.Background(), id)
		if e == nil {
			m.appendTrail(id, row.WorkspaceID, activitymodel.TrailSourceOtto, activitymodel.TrailKindSession, activitymodel.TrailLevelInfo, "Auto-approved trust/permission prompt for "+provider)
		}
	})
}

// BroadcastMessage sends source literal text to eligible agents, preserving
// per-recipient failure isolation. nil targets means all; nonnil empty means none.
func (m *Manager) BroadcastMessage(ctx context.Context, workspace, text string, targets []string) ([]string, error) {
	rows, e := m.LiveAgentSessions(ctx, workspace)
	if e != nil {
		return nil, e
	}
	hit := []string{}
	for _, row := range rows {
		live := row.Status == sessionmodel.Running || row.Status == sessionmodel.Working || row.Status == sessionmodel.Idle
		targeted := targets == nil
		for _, id := range targets {
			if id == row.ID {
				targeted = true
				break
			}
		}
		if row.Kind != sessionmodel.Agent || !live || !targeted {
			continue
		}
		if e := m.SubmitText(ctx, row.ID, text); e != nil {
			slog.Warn("broadcast failed", "session", row.ID, "error", e)
			continue
		}
		m.RecordUserMessage(ctx, row.ID, text)
		hit = append(hit, row.ID)
	}
	return hit, nil
}
func (m *Manager) PruneActivityTrail(ctx context.Context, keep int64, since *chronotime.Time) uint64 {
	if m.options.Activity == nil {
		return 0
	}
	n, e := m.options.Activity.PruneTrail(ctx, keep, since)
	if e != nil {
		slog.Warn("prune activity trail", "error", e)
		return 0
	}
	return n
}
