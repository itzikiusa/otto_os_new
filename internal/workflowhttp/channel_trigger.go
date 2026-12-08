package workflowhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/channels"
	"otto/internal/core"
	"otto/internal/textutil"
	"otto/internal/workflows"
	"strings"
	"sync"
)

// ChannelTrigger borrows the real handler's stores, service and source location
// policy. The receiving bridge owns channel authentication; a channel User is
// origin metadata and never becomes an Otto principal. Close this owner before
// the borrowed handler/service. Accepted runs remain owned by Service.
type ChannelTrigger struct {
	handler  *Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

var _ channels.ChannelWorkflowTrigger = (*ChannelTrigger)(nil)

func NewChannelTrigger(parent context.Context, handler *Handler) (*ChannelTrigger, error) {
	if parent == nil || handler == nil || handler.o.Service == nil {
		return nil, errors.New("workflow channel trigger requires actual lifetime and constructed handler")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	handler.mu.Lock()
	closed := handler.closed
	handler.mu.Unlock()
	if closed {
		return nil, errors.New("workflow handler closed")
	}
	ctx, cancel := context.WithCancel(parent)
	return &ChannelTrigger{handler: handler, ctx: ctx, cancel: cancel}, nil
}
func (t *ChannelTrigger) begin(ctx context.Context) (context.Context, func(), bool) {
	if t == nil || ctx == nil || ctx.Err() != nil {
		return nil, nil, false
	}
	t.mu.Lock()
	if t.closed || t.ctx.Err() != nil {
		t.mu.Unlock()
		return nil, nil, false
	}
	t.handler.mu.Lock()
	closed := t.handler.closed
	t.handler.mu.Unlock()
	if closed {
		t.mu.Unlock()
		return nil, nil, false
	}
	t.requests.Add(1)
	t.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(t.ctx, cancel)
	return owned, func() { stop(); cancel(); t.requests.Done() }, true
}
func (t *ChannelTrigger) Close() {
	if t == nil {
		return
	}
	t.once.Do(func() { t.mu.Lock(); t.closed = true; t.mu.Unlock(); t.cancel() })
	t.requests.Wait()
}
func chatAck(reply string) *channels.ChannelTriggerAck {
	return &channels.ChannelTriggerAck{Reply: reply}
}
func (t *ChannelTrigger) startNamed(ctx context.Context, wf workflows.Workflow, input any, detail *string, q channels.ChannelTriggerInput) *channels.ChannelTriggerAck {
	ws, err := t.handler.o.Workspaces.Get(ctx, wf.WorkspaceID)
	if err != nil {
		return nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil
	}
	if err = t.handler.location(ctx, ws, raw, false); err != nil {
		reason := err.Error()
		var domain core.Error
		if errors.As(err, &domain) && domain.Kind == core.Invalid {
			reason = domain.Detail
		}
		return chatAck(fmt.Sprintf("⚠️ Can't start **%s**: %s.", wf.Name, reason))
	}
	run, err := t.handler.o.Service.Start(ctx, workflows.StartRequest{WorkflowID: wf.ID, WorkspaceID: wf.WorkspaceID, Input: raw})
	if err != nil {
		return nil
	}
	tail := "Working through the steps now."
	if detail != nil {
		tail = *detail
	}
	return chatAck(fmt.Sprintf("%s **%s** (run `%s`). %s Reply `status` · `skip` · `abort` · `help` in this thread to control it.", workflows.AckPrefix, wf.Name, run.ID, tail))
}
func chatInput(q channels.ChannelTriggerInput, prompt string) map[string]any {
	return map[string]any{"trigger": "chat", "origin_workspace_id": q.WorkspaceID, "channel": q.Channel, "chat": q.Chat, "thread": q.Thread, "user": q.User, "prompt": prompt, "msg": prompt, "raw": q.Text}
}
func (t *ChannelTrigger) active(ctx context.Context, q channels.ChannelTriggerInput) *workflows.WorkflowRun {
	id, err := t.handler.o.Store.FindActiveRunForChat(ctx, q.WorkspaceID, q.Channel, q.Chat, q.Thread)
	if err != nil || id == nil {
		return nil
	}
	run, err := t.handler.o.Store.GetRun(ctx, *id)
	if err != nil {
		return nil
	}
	return &run
}
func (t *ChannelTrigger) TryStart(ctx context.Context, q channels.ChannelTriggerInput) *channels.ChannelTriggerAck {
	ctx, done, ok := t.begin(ctx)
	if !ok {
		return nil
	}
	defer done()
	if cmd := workflows.ParseWorkflowCommand(q.Text); cmd != nil {
		wf, err := t.handler.o.Store.FindByName(ctx, cmd.Name, q.WorkspaceID)
		if err != nil || wf == nil {
			return nil
		}
		input := chatInput(q, cmd.Msg)
		input["name"] = cmd.Name
		input["jira_ticket"] = cmd.JiraTicket
		input["working_directory"] = cmd.WorkingDirectory
		input["base"] = cmd.Branch
		input["pr"] = cmd.PR
		input["pr_branch"] = cmd.PRBranch
		input["relevant_info"] = cmd.RelevantInfo
		input["goals"] = cmd.Goals
		input["raw"] = cmd.Raw
		goals := "none"
		if len(cmd.Goals) > 0 {
			goals = strings.Join(cmd.Goals, "; ")
		}
		detail := "Working through the steps now — goals: " + goals + "."
		if cmd.BranchNote != nil {
			detail += "\n⚠️ " + *cmd.BranchNote
		}
		return t.startNamed(ctx, *wf, input, &detail, q)
	}
	if cmd := workflows.ParseRunCommand(q.Text); cmd != nil {
		wf, err := t.handler.o.Store.FindByName(ctx, cmd.Name, q.WorkspaceID)
		if err != nil {
			return nil
		}
		if wf != nil {
			return t.startNamed(ctx, *wf, chatInput(q, cmd.Prompt), nil, q)
		}
		if cmd.Explicit {
			return chatAck(fmt.Sprintf("No workflow named **%s**. Check `Workflows` for the exact name.", cmd.Name))
		}
	}
	if workflows.IsOwnAck(q.Text) {
		return nil
	}
	stripped := strings.TrimSpace(workflows.StripSlackTokens(q.Text))
	if stripped == "" {
		return nil
	}
	triggers, err := t.handler.o.Triggers.ListEnabledByKind(ctx, "chat")
	if err != nil {
		return nil
	}
	candidates := workflows.BindingCandidates(triggers, q.Channel, q.Chat, q.Thread, strings.Contains(q.Text, "<@"))
	var chosen *workflows.Workflow
	for _, candidate := range candidates {
		wf, err := t.handler.o.Store.Get(ctx, candidate.WorkflowID)
		if err == nil && wf.WorkspaceID == q.WorkspaceID {
			chosen = &wf
			break
		}
	}
	if chosen == nil {
		return nil
	}
	if q.Thread != nil {
		if run := t.active(ctx, q); run != nil && run.WorkflowID == chosen.ID {
			var input map[string]json.RawMessage
			_ = json.Unmarshal(run.Input, &input)
			var thread string
			if json.Unmarshal(input["thread"], &thread) == nil && thread == *q.Thread {
				return chatAck(fmt.Sprintf("**%s** is already running in this thread (run `%s`). Reply `status` · `skip` · `abort` · `help` to control it.", chosen.Name, run.ID))
			}
		}
	}
	return t.startNamed(ctx, *chosen, chatInput(q, stripped), nil, q)
}
func workflowChatStatus(run workflows.WorkflowRun, name *string) string {
	var input map[string]json.RawMessage
	_ = json.Unmarshal(run.Input, &input)
	var title string
	if json.Unmarshal(input["name"], &title) != nil {
		if name != nil {
			title = *name
		} else {
			title = "workflow"
		}
	}
	lines := []string{fmt.Sprintf("📊 *%s* — run `%s` · %s", title, workflows.ShortID(run.ID), run.Status)}
	for _, node := range run.Nodes {
		icon := map[workflows.NodeStatus]string{workflows.NodeSuccess: "✓", workflows.NodeRunning: "▶", workflows.NodePending: "·", workflows.NodeError: "✗", workflows.NodeSkipped: "⤼"}[node.Status]
		duration := ""
		if node.DurationMS != nil {
			duration = fmt.Sprintf(" (%.1fs)", float64(*node.DurationMS)/1000)
		}
		lines = append(lines, icon+" "+node.NodeID+duration)
	}
	for _, node := range run.Nodes {
		if node.Status == workflows.NodeRunning {
			if len(node.Logs) > 0 {
				lines = append(lines, "… "+textutil.PrefixChars(node.Logs[len(node.Logs)-1], 160))
			}
			break
		}
	}
	return strings.Join(lines, "\n")
}
func (t *ChannelTrigger) TryControl(ctx context.Context, q channels.ChannelTriggerInput) *channels.ChannelTriggerAck {
	ctx, done, ok := t.begin(ctx)
	if !ok {
		return nil
	}
	defer done()
	control, ok := workflows.ParseWFControl(q.Text)
	if !ok {
		return nil
	}
	if control == workflows.ControlHelp {
		reply := workflows.WFControlsHelp()
		if definitions, err := t.handler.o.Store.List(ctx, q.WorkspaceID); err == nil && len(definitions) > 0 {
			reply += "\n\n*3. Available workflows* (use as `Name:`):\n"
			for _, wf := range definitions {
				hint, _, _ := strings.Cut(wf.Description, "\n")
				hint = strings.TrimSpace(hint)
				reply += "• *" + wf.Name + "*"
				if hint != "" {
					reply += " — " + hint
				}
				reply += "\n"
			}
		}
		return chatAck(strings.TrimRight(reply, " \t\r\n"))
	}
	run := t.active(ctx, q)
	if run == nil {
		return nil
	}
	short := workflows.ShortID(run.ID)
	switch control {
	case workflows.ControlStatus:
		var name *string
		if wf, err := t.handler.o.Store.Get(ctx, run.WorkflowID); err == nil {
			name = &wf.Name
		}
		return chatAck(workflowChatStatus(*run, name))
	case workflows.ControlSkip:
		current := ""
		for _, node := range run.Nodes {
			if node.Status == workflows.NodeRunning {
				current = node.NodeID
				break
			}
		}
		if current == "" {
			return chatAck(fmt.Sprintf("No step of run `%s` is running right now — nothing to skip.", short))
		}
		if wf, err := t.handler.o.Store.DefinitionForRun(ctx, *run); err == nil {
			for _, node := range wf.Graph.Nodes {
				if node.ID == current && node.Kind == "human_approval" {
					return chatAck(fmt.Sprintf("⏸️ Run `%s` is waiting for an approval — approve or reject it in Otto; an approval step can't be skipped.", short))
				}
			}
		}
		if skipped, err := t.handler.o.Service.RequestSkipNode(ctx, run.ID, current); err != nil || !skipped {
			return nil
		}
		return chatAck(fmt.Sprintf("⏭️ Skipping the current step of run `%s`.", short))
	case workflows.ControlAbort:
		rev, err := t.handler.o.Service.Cancel(ctx, run.ID)
		return chatAck(workflows.AbortReply(short, rev, err))
	}
	return nil
}
