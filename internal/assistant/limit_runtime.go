package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/assistantrepo"
	"otto/internal/chronotime"
	"otto/internal/events"
	"time"
)

func (s *Threads) onLimit(ctx context.Context, owner, threadID string, route RouteTarget, hit LimitHit, source string) {
	now := chronotime.Now()
	state := StateFor(route.Provider, route.AccountID, hit, source, now)
	settings, snapshot := s.LoadSettings(ctx, owner)
	snapshot = UpsertSnapshot(snapshot, state, now)
	_ = s.repo.SetLimits(ctx, owner, wire(snapshot))
	thread, e := s.repo.GetThread(ctx, owner, threadID)
	if e != nil {
		return
	}
	suggestion := Alternative(settings, route.Provider)
	label := DisplayProvider(route.Provider) + " limit reached"
	if state.Until != nil {
		label += " until " + *state.Until
	}
	auto := (settings.AutoFailover || thread.FailoverChoice == "switch") && suggestion != nil && !thread.RoutePinned
	var taskID *string
	if auto || thread.FailoverChoice == "stay" || suggestion == nil {
		s.systemTurn(ctx, owner, threadID, "limit", label, wire(map[string]any{"limit": state}))
		if auto && suggestion != nil {
			provider := suggestion.Provider
			s.accepted(func() {
				for i := 0; i < 240; i++ {
					if !IsInFlight(threadID) {
						break
					}
					if !sleepFor(s.ctx, 500*time.Millisecond) {
						return
					}
				}
				s.resendLastOn(s.ctx, owner, threadID, provider)
			})
		}
	} else {
		alt := *suggestion
		already := false
		if queue, e := s.repo.NeedsYou(ctx, owner); e == nil {
			for _, t := range queue {
				if t.Kind == "limit" && t.ThreadID != nil && *t.ThreadID == threadID {
					already = true
					break
				}
			}
		}
		if !already {
			prompt := label + " — continue on " + DisplayProvider(alt.Provider) + "?"
			t, e := s.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, ThreadID: &threadID, Kind: "limit", State: "needs_you", Title: prompt, Origin: "thread", NeedsYou: wire(map[string]any{"kind": "limit", "prompt": prompt, "limit": state, "suggestion": alt})})
			if e == nil {
				s.emitTask(ctx, t)
				taskID = &t.ID
				s.systemTurn(ctx, owner, threadID, "limit", prompt, wire(map[string]any{"limit": state, "task_id": t.ID}))
			}
		}
	}
	var sr *json.RawMessage
	if suggestion != nil {
		v := wire(suggestion)
		sr = &v
	}
	_, _ = s.o.Events.Publish(events.AssistantLimit{UserID: owner, ThreadID: &threadID, Limit: wire(state), Suggestion: sr, TaskID: taskID, AutoSwitched: auto})
}
func (s *Threads) emitTask(ctx context.Context, t assistantrepo.Task) {
	_, _ = s.o.Events.Publish(events.AssistantTaskUpdate{UserID: t.OwnerUserID, Task: wire(t)})
	count, _ := s.repo.CountNeedsYou(ctx, t.OwnerUserID)
	_, _ = s.o.Events.Publish(events.AssistantNeedsYou{UserID: t.OwnerUserID, Task: wire(t), OpenCount: count})
}
func (s *Threads) resendLastOn(ctx context.Context, owner, thread, provider string) {
	turns, e := s.repo.ListTurns(ctx, thread, nil, 50)
	if e != nil {
		return
	}
	var last *assistantrepo.Turn
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Role == "user" {
			last = &turns[i]
			break
		}
	}
	if last == nil {
		return
	}
	settings, _ := s.LoadSettings(ctx, owner)
	target := RouteTarget{Provider: provider}
	for _, t := range settings.Targets.all() {
		if t.Provider == provider {
			target = t
			break
		}
	}
	_, e = s.Send(ctx, owner, thread, SendReq{Text: last.Text, Origin: stringPointer("app")}, &target)
	if e != nil {
		s.systemTurn(ctx, owner, thread, "limit", fmt.Sprintf("Couldn't continue on %s: %v. Send the message again.", DisplayProvider(provider), e), nil)
	}
}
