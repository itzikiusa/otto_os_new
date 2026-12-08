package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/swarmrepo"
	"strings"
)

func (s *Service) executeSwarmTask(ctx context.Context, node Node, input json.RawMessage) (json.RawMessage, []string, error) {
	if s.o.Swarm == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: swarm_task (actual Swarm repository unavailable)")
	}
	p := bindingFields(node.Params)
	swarm, ok := stringSpec(p, "swarm_id")
	if !ok {
		return nil, nil, invalid("swarm_task: missing swarm_id")
	}
	projectID, ok := stringSpec(p, "project_id")
	if !ok {
		return nil, nil, invalid("swarm_task: missing project_id")
	}
	title, ok := stringSpec(p, "title")
	if !ok {
		title = "Workflow-generated task"
	}
	description, _ := stringSpec(p, "description")
	if object := objectValue(input); object != nil {
		object.Range(func(key string, value any) bool {
			replacement, ok := value.(string)
			if !ok {
				raw, _ := orderedjson.Marshal(value)
				replacement = string(raw)
			}
			title = strings.ReplaceAll(title, "{"+key+"}", replacement)
			description = strings.ReplaceAll(description, "{"+key+"}", replacement)
			return true
		})
	}
	project, e := s.o.Swarm.GetProject(ctx, projectID)
	if e != nil {
		return nil, nil, core.Error{Kind: core.NotFound, Detail: "swarm_task: project: " + e.Error()}
	}
	if project.SwarmID != swarm {
		return nil, nil, invalid("swarm_task: project not in given swarm")
	}
	task, e := s.o.Swarm.CreateTask(ctx, swarmrepo.NewTask{ProjectID: project.ID, SwarmID: swarm, WorkspaceID: project.WorkspaceID, Title: title, Description: description, Status: "todo", Priority: "medium", DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`[]`), CreatedBy: "workflow-engine"})
	if e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "swarm_task: create: " + e.Error()}
	}
	return encodeRaw(map[string]any{"task_id": task.ID, "title": task.Title, "status": task.Status}), []string{"swarm_task: enqueued '" + task.Title + "'"}, nil
}
