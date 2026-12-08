package automation

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/workflows"
	"strings"
)

func (h *scheduledHTTP) validateWorkflow(ctx context.Context, ws string, id *string) error {
	if id == nil {
		return invalidTask("kind=workflow requires a workflow_id")
	}
	wf, e := workflows.NewStore(h.o.Service.o.Tasks.store).Get(ctx, *id)
	if e != nil {
		return invalidTask("workflow_id not found")
	}
	if wf.WorkspaceID != ws {
		return invalidTask("workflow belongs to a different workspace")
	}
	return nil
}
func (h *scheduledHTTP) convert(w http.ResponseWriter, r *http.Request, a auth.Context, task ScheduledTask, disable bool) error {
	ctx := r.Context()
	if ws, e := h.o.Service.o.Workspaces.Get(ctx, task.WorkspaceID); e == nil && ws.Archived {
		return core.Error{Kind: core.Conflict, Detail: "workspace is archived"}
	}
	if disable && (task.CreatedBy == nil || *task.CreatedBy != a.EffectiveUser.ID) {
		if e := h.role(ctx, a, task.WorkspaceID, auth.Admin); e != nil {
			return e
		}
	}
	provider := h.resolveProvider(ctx, task.WorkspaceID, task.Provider)
	params, _ := sourceJSON(struct {
		Prompt   string `json:"prompt"`
		Provider string `json:"provider"`
	}{task.Prompt, provider})
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "trigger", Kind: "manual_trigger", Name: "Start", X: 40, Y: 80, Params: json.RawMessage("null")}, {ID: "agent", Kind: "agent_prompt", Name: task.Name, X: 320, Y: 80, Params: params}}, Edges: []workflows.Edge{{ID: "trigger-agent", Source: "trigger", Target: "agent"}}}
	dest := DestinationKind(task.Destination)
	if dest == "slack" || dest == "telegram" {
		params, _ := sourceJSON(struct {
			Channel string `json:"channel"`
			Message string `json:"message"`
		}{dest, "{reply}"})
		graph.Nodes = append(graph.Nodes, workflows.Node{ID: "notify", Kind: "channel_notify", Name: "Notify", X: 600, Y: 80, Params: params})
		graph.Edges = append(graph.Edges, workflows.Edge{ID: "agent-notify", Source: "agent", Target: "notify"})
	}
	repo := workflows.NewStore(h.o.Service.o.Tasks.store)
	wf, e := repo.Create(ctx, task.WorkspaceID, task.Name+" (from scheduled task)", "Converted from scheduled task "+task.ID, "", graph, a.EffectiveUser.ID)
	if e != nil {
		return e
	}
	discard := func() {
		if e := repo.Delete(ctx, wf.ID); e != nil {
			slog.Warn("convert to workflow: rollback failed", "workflow", wf.ID, "error", e)
		}
	}
	spec := task.Schedule
	value, e := orderedjson.Decode(spec)
	if e == nil {
		if obj, ok := value.(*orderedjson.Object); ok && strings.TrimSpace(task.Timezone) != "" {
			obj.Set("timezone", task.Timezone)
			spec, e = orderedjson.Marshal(obj)
		}
	}
	if e != nil {
		discard()
		return e
	}
	actor := a.EffectiveUser.ID
	trigger, e := workflows.NewTriggersStore(h.o.Service.o.Tasks.store).Create(ctx, workflows.NewWorkflowTrigger{WorkflowID: wf.ID, Kind: "schedule", Spec: spec, Enabled: task.Enabled}, &actor)
	if e != nil {
		discard()
		return e
	}
	if disable {
		no := false
		if _, e = h.o.Service.o.Tasks.Update(ctx, task.ID, ScheduledTaskPatch{Enabled: &no}); e != nil {
			discard()
			return e
		}
	}
	scheduledJSON(w, r, 200, struct {
		WorkflowID string  `json:"workflow_id"`
		TriggerID  *string `json:"trigger_id"`
	}{wf.ID, &trigger.ID})
	return nil
}
