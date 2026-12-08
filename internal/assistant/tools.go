package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"otto/internal/assistantdocs"
	"otto/internal/assistantrepo"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type ToolName struct{ Segment, MCP string }

var agentToolNames = []ToolName{{"remember", "assistant_remember"}, {"forget", "assistant_forget"}, {"recall", "assistant_recall"}, {"reminder", "assistant_create_reminder"}, {"task", "assistant_create_task"}, {"task_update", "assistant_update_task"}, {"delegate", "assistant_delegate"}, {"approval", "assistant_request_approval"}}

func AgentToolNames() []ToolName { return append([]ToolName{}, agentToolNames...) }

type AgentTools struct {
	memories    *Memories
	tasks       *Tasks
	delegations *Delegations
}

func NewAgentTools(memories *Memories, tasks *Tasks, delegations *Delegations) (*AgentTools, error) {
	if memories == nil || tasks == nil || delegations == nil || memories.threads != tasks.threads || delegations.tasks != tasks {
		return nil, errors.New("assistant tools: same actual memory, task and delegation host required")
	}
	return &AgentTools{memories, tasks, delegations}, nil
}
func toolArg(body json.RawMessage, key string) *string {
	value := valueString(body, key)
	if value == nil {
		return nil
	}
	*value = strings.TrimSpace(*value)
	if *value == "" {
		return nil
	}
	return value
}
func requiredToolArg(body json.RawMessage, key string) (string, error) {
	value := toolArg(body, key)
	if value == nil {
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("`%s` is required", key)}
	}
	return *value, nil
}

// The immutable token binding wins even when it is an empty stored string;
// only the body argument is trimmed and filtered for emptiness.
func CallingSession(actor auth.Context, body json.RawMessage) *string {
	if actor.ManagedSessionID != nil {
		return cloneString(actor.ManagedSessionID)
	}
	return toolArg(body, "session_id")
}
func (t *AgentTools) resolveThread(ctx context.Context, actor auth.Context, sid *string) (*assistantrepo.Thread, error) {
	if sid == nil {
		return nil, nil
	}
	row, e := t.tasks.threads.o.Manager.Get(ctx, *sid)
	if e != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "unknown session_id"}
	}
	if row.CreatedBy != actor.EffectiveUser.ID {
		return nil, core.Error{Kind: core.Forbidden, Detail: "not your session"}
	}
	id := valueString(row.Meta, "assistant_thread")
	if id == nil {
		return nil, core.Error{Kind: core.Forbidden, Detail: "not an Otto Assistant session"}
	}
	thread, e := t.tasks.threads.repo.GetThread(ctx, actor.EffectiveUser.ID, *id)
	if e != nil {
		return nil, e
	}
	return &thread, nil
}
func (t *AgentTools) Run(ctx context.Context, actor auth.Context, tool string, body json.RawMessage) (json.RawMessage, error) {
	known := false
	for _, entry := range agentToolNames {
		if entry.Segment == tool {
			known = true
			break
		}
	}
	if !known {
		return nil, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("assistant tool '%s'", tool)}
	}
	value, e := orderedjson.Decode(body)
	if e != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: e.Error()}
	}
	body, e = orderedjson.Marshal(value)
	if e != nil {
		return nil, e
	}
	thread, e := t.resolveThread(ctx, actor, CallingSession(actor, body))
	if e != nil {
		return nil, e
	}
	if thread != nil && thread.Incognito && (tool == "remember" || tool == "forget" || tool == "recall") {
		return nil, core.Error{Kind: core.Invalid, Detail: "this is an incognito thread: no memory reads or writes"}
	}
	var tid *string
	if thread != nil {
		tid = &thread.ID
	}
	owner := actor.EffectiveUser.ID
	switch tool {
	case "remember":
		text, e := requiredToolArg(body, "text")
		if e != nil {
			return nil, e
		}
		tags := []string{}
		raw := nestedRaw(body, "tags")
		if validated, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}}); e == nil {
			_ = json.Unmarshal(validated, &tags)
		}
		row, pending, e := t.memories.RememberFromAgent(ctx, owner, tid, text, toolArg(body, "kind"), tags)
		if e != nil {
			return nil, e
		}
		return wire(map[string]any{"memory": MemoryToWire(row), "pending": pending}), nil
	case "forget":
		query, e := requiredToolArg(body, "query")
		if e != nil {
			return nil, e
		}
		gone, tokens, e := t.memories.ForgetMatching(ctx, owner, query)
		if e != nil {
			return nil, e
		}
		if tid != nil {
			t.memories.ForgotChip(ctx, owner, *tid, gone, tokens)
		}
		rows := []AssistantMemory{}
		for _, row := range gone {
			rows = append(rows, MemoryToWire(row))
		}
		return wire(map[string]any{"forgotten": rows, "undo_tokens": tokens}), nil
	case "recall":
		k := int64(10)
		raw := nestedRaw(body, "k")
		if normalized, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Int64}); e == nil {
			_ = json.Unmarshal(normalized, &k)
		}
		if k < 1 {
			k = 1
		}
		if k > 20 {
			k = 20
		}
		accepted, _, e := t.memories.List(ctx, owner, toolArg(body, "query"), k)
		if e != nil {
			return nil, e
		}
		profile := ""
		if doc, e := assistantdocs.ReadProfile(assistantdocs.AssistantDir(t.tasks.threads.o.DataDir, owner)); e == nil {
			profile = doc.Content
		}
		rows := []AssistantMemory{}
		for i, row := range accepted {
			if int64(i) >= k {
				break
			}
			rows = append(rows, MemoryToWire(row))
		}
		return wire(map[string]any{"profile": profile, "memories": rows}), nil
	case "reminder":
		title, e := requiredToolArg(body, "text")
		if e != nil {
			return nil, e
		}
		runAt, e := requiredToolArg(body, "run_at")
		if e != nil {
			return nil, e
		}
		row, e := t.tasks.Create(ctx, owner, CreateTaskReq{Kind: "reminder", Title: title, Detail: toolArg(body, "detail"), ThreadID: tid, RunAt: &runAt, Timezone: toolArg(body, "timezone"), Origin: stringPointer("thread")}, true)
		if e != nil {
			return nil, e
		}
		return wire(row), nil
	case "task":
		title, e := requiredToolArg(body, "title")
		if e != nil {
			return nil, e
		}
		row, e := t.tasks.Create(ctx, owner, CreateTaskReq{Kind: "task", Title: title, Detail: toolArg(body, "detail"), ThreadID: tid, Origin: stringPointer("thread")}, true)
		if e != nil {
			return nil, e
		}
		return wire(row), nil
	case "task_update":
		id, e := requiredToolArg(body, "task_id")
		if e != nil {
			return nil, e
		}
		state, e := requiredToolArg(body, "state")
		if e != nil {
			return nil, e
		}
		result := nestedRaw(body, "result")
		if string(result) == "null" {
			result = nil
		}
		row, e := t.tasks.AgentUpdate(ctx, owner, tid, id, state, result, toolArg(body, "question"), nestedRaw(body, "options"))
		if e != nil {
			return nil, e
		}
		return wire(row), nil
	case "delegate":
		name, e := requiredToolArg(body, "agent")
		if e != nil {
			return nil, e
		}
		directive, e := requiredToolArg(body, "directive")
		if e != nil {
			return nil, e
		}
		row, e := t.delegations.Delegate(ctx, actor.EffectiveUser, tid, name, directive)
		if e != nil {
			return nil, e
		}
		return wire(row), nil
	case "approval":
		response, e := t.tasks.RequestApproval(ctx, owner, tid, body)
		if e != nil {
			return nil, e
		}
		return wire(response), nil
	}
	return nil, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("assistant tool '%s'", tool)}
}
