package automation

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/state"
	"otto/internal/textutil"
	"otto/internal/workflows"
	"strings"
	"sync"
)

type RunNoticeOptions struct {
	Store         *state.Store
	Notifications *notifications.Service
	Events        *events.Bus
}
type RunNotice struct {
	Key                 string
	Severity            events.NoticeSeverity
	Title, Body, Route  string
	WorkspaceID, UserID *string
}
type RunNotices struct {
	o               RunNoticeOptions
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	streaks         map[string]bool
	closed, started bool
	wg              sync.WaitGroup
	once            sync.Once
	done            chan struct{}
}

func NewRunNotices(ctx context.Context, o RunNoticeOptions) (*RunNotices, error) {
	if ctx == nil || o.Store == nil || o.Notifications == nil || o.Events == nil {
		return nil, internal("automation notices require actual state, notification service, event bus and lifetime")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	life, cancel := context.WithCancel(ctx)
	return &RunNotices{o: o, ctx: life, cancel: cancel, streaks: map[string]bool{}, done: make(chan struct{})}, nil
}
func (n *RunNotices) Close() {
	n.once.Do(func() {
		n.mu.Lock()
		n.closed = true
		n.cancel()
		n.mu.Unlock()
		go func() { n.wg.Wait(); close(n.done) }()
	})
	<-n.done
}
func StreakKey(kind, id string) string { return "automation:" + kind + ":" + id }
func (n *RunNotices) beginStreak(key string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.streaks[key] {
		return false
	}
	n.streaks[key] = true
	return true
}
func (n *RunNotices) Clear(key string) { n.mu.Lock(); delete(n.streaks, key); n.mu.Unlock() }
func (n *RunNotices) clearApprovalGates(id string) {
	prefix := approvalGatePrefix(id)
	n.mu.Lock()
	for key := range n.streaks {
		if strings.HasPrefix(key, prefix) {
			delete(n.streaks, key)
		}
	}
	n.mu.Unlock()
}
func approvalGatePrefix(id string) string { return "automation:workflow_approval:" + id + ":" }
func clipNotice(s string, max int) string {
	return textutil.ClipChars(strings.Join(strings.Fields(s), " "), max)
}
func (n *RunNotices) Post(ctx context.Context, entry RunNotice) error {
	n.mu.Lock()
	if n.closed || n.ctx.Err() != nil {
		n.mu.Unlock()
		return internal("automation notice service is closed")
	}
	n.wg.Add(1)
	n.mu.Unlock()
	defer n.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(n.ctx, cancel)
	defer func() { stop(); cancel() }()
	_, e := n.o.Notifications.Create(ctx, notifications.NewNotice{Kind: events.NoticeKindSystem, Severity: entry.Severity, Title: entry.Title, Body: clipNotice(entry.Body, 300), SourceKey: &entry.Key, Action: &events.NoticeAction{Kind: events.NoticeActionOpenRoute, Route: entry.Route, WorkspaceID: entry.WorkspaceID}, UserID: entry.UserID})
	return e
}
func (n *RunNotices) NotifyFailure(ctx context.Context, entry RunNotice) error {
	if !n.beginStreak(entry.Key) {
		return nil
	}
	return n.Post(ctx, entry)
}

type noticeVerdict uint8

const (
	verdictFailed noticeVerdict = iota
	verdictSucceeded
	verdictNeedsApproval
	verdictNothing
)

func runVerdict(status string, waiting bool) noticeVerdict {
	switch status {
	case "error":
		return verdictFailed
	case "success":
		return verdictSucceeded
	case "running":
		if waiting {
			return verdictNeedsApproval
		}
	}
	return verdictNothing
}
func loopNotice(status string) (events.NoticeSeverity, string, bool) {
	switch status {
	case "exhausted":
		return events.NoticeSeverityWarn, "ran out of budget", true
	case "blocked":
		return events.NoticeSeverityWarn, "is blocked and needs you", true
	case "failed":
		return events.NoticeSeverityError, "failed", true
	case "succeeded":
		return events.NoticeSeverityInfo, "reached its goal", true
	}
	return "", "", false
}
func (n *RunNotices) onWorkflow(ctx context.Context, event events.WorkflowRunUpdated) {
	if event.Status == "success" || event.Status == "error" || event.Status == "canceled" {
		n.clearApprovalGates(event.RunID)
	}
	verdict := runVerdict(event.Status, event.WaitingApproval)
	if verdict == verdictNothing {
		return
	}
	var gate *string
	if verdict == verdictNeedsApproval {
		node := ""
		if event.NodeID != nil {
			node = *event.NodeID
		}
		value := approvalGatePrefix(event.RunID) + node
		gate = &value
		if !n.beginStreak(value) {
			return
		}
	}
	repo := workflows.NewStore(n.o.Store)
	run, e := repo.RunHead(ctx, event.RunID, false)
	if e != nil || run == nil {
		return
	}
	key := StreakKey("workflow", run.WorkflowID)
	if verdict == verdictSucceeded {
		n.Clear(key)
		return
	}
	wf, e := repo.Get(ctx, run.WorkflowID)
	if e != nil {
		return
	}
	entry := RunNotice{Key: key, Severity: events.NoticeSeverityError, Route: "workflows/" + wf.ID + "/runs/" + run.ID, WorkspaceID: &run.WorkspaceID, UserID: &wf.CreatedBy}
	if gate != nil {
		entry.Key = *gate
		entry.Severity = events.NoticeSeverityWarn
		entry.Title = "Workflow “" + wf.Name + "” is waiting for your approval"
		entry.Body = "A human-approval step paused the run. Open it to approve or reject."
		n.log(n.Post(ctx, entry))
		return
	}
	entry.Title = "Workflow “" + wf.Name + "” failed"
	entry.Body = "The run ended with an error."
	if run.Error != nil {
		entry.Body = *run.Error
	}
	n.log(n.NotifyFailure(ctx, entry))
}
func (n *RunNotices) onGoal(ctx context.Context, event events.GoalLoopUpdated) {
	key := StreakKey("goal_loop", event.LoopID)
	severity, what, ok := loopNotice(event.Status)
	if !ok {
		if event.Status == "running" {
			n.Clear(key)
		}
		return
	}
	if !n.beginStreak(key) {
		return
	}
	goal, e := NewGoalLoopsRepo(n.o.Store).Get(ctx, event.LoopID)
	if e != nil {
		return
	}
	body := ""
	if goal.Error != nil {
		body = *goal.Error
	} else if goal.Summary != nil {
		body = *goal.Summary
	}
	n.log(n.Post(ctx, RunNotice{Key: key, Severity: severity, Title: "Goal loop “" + goal.Name + "” " + what, Body: body, Route: "loops/" + goal.ID, WorkspaceID: &goal.WorkspaceID, UserID: &goal.CreatedBy}))
}
func (n *RunNotices) log(e error) {
	if e != nil {
		slog.Warn("automation notice", "error", e)
	}
}

// StartListener is explicit root composition. It parks on the actual bus;
// no ticker/supervisor or copied-profile job is activated by construction.
func (n *RunNotices) StartListener(ctx context.Context) error {
	if ctx == nil {
		return internal("automation notice listener requires lifetime")
	}
	n.mu.Lock()
	if n.closed || n.ctx.Err() != nil {
		n.mu.Unlock()
		return internal("automation notice service is closed")
	}
	if n.started {
		n.mu.Unlock()
		return nil
	}
	if e := ctx.Err(); e != nil {
		n.mu.Unlock()
		return e
	}
	n.started = true
	n.wg.Add(1)
	sub := n.o.Events.Subscribe()
	n.mu.Unlock()
	go func() {
		defer n.wg.Done()
		defer sub.Close()
		ctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(n.ctx, cancel)
		defer func() { stop(); cancel() }()
		for {
			event, e := sub.Recv(ctx)
			if e != nil {
				var lag *events.LaggedError
				if errors.As(e, &lag) {
					slog.Warn("automation notices lagged", "error", e)
					continue
				}
				return
			}
			switch event := event.(type) {
			case events.WorkflowRunUpdated:
				n.onWorkflow(ctx, event)
			case events.GoalLoopUpdated:
				n.onGoal(ctx, event)
			}
		}
	}()
	return nil
}
