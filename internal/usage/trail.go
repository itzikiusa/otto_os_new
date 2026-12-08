package usage

import (
	"bytes"
	"encoding/json"
	"otto/internal/activitymodel"
	"otto/internal/serdejson"
	"otto/internal/usage/pricing"
	"strconv"
)

// WorkRef is the source optional work attribution consumed by usage ingestion.
// It has no persistence or authorization behavior.
type WorkRef struct {
	RepoID      *string `json:"repo_id,omitempty"`
	Branch      *string `json:"branch,omitempty"`
	PRNumber    *int64  `json:"pr_number,omitempty"`
	StoryID     *string `json:"story_id,omitempty"`
	SwarmTaskID *string `json:"swarm_task_id,omitempty"`
	WorkflowID  *string `json:"workflow_id,omitempty"`
	Channel     *string `json:"channel,omitempty"`
	ReviewID    *string `json:"review_id,omitempty"`
	Origin      *string `json:"origin,omitempty"`
}

func sourceValue(raw json.RawMessage) (any, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return normalizeValue(value), nil
}
func WorkFromMeta(meta json.RawMessage) WorkRef {
	value, err := sourceValue(meta)
	if err != nil {
		return WorkRef{}
	}
	object, ok := value.(map[string]any)
	if !ok {
		return WorkRef{}
	}
	raw, err := json.Marshal(object["work"])
	if err != nil {
		return WorkRef{}
	}
	names := []string{"repo_id", "branch", "pr_number", "story_id", "swarm_task_id", "workflow_id", "channel", "review_id", "origin"}
	schema := serdejson.Schema{Name: "WorkRef"}
	for _, name := range names {
		kind := serdejson.String
		if name == "pr_number" {
			kind = serdejson.Int64
		}
		schema.Fields = append(schema.Fields, serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: true})
	}
	selected, parseErr := serdejson.Parse(raw, schema)
	if parseErr != nil {
		return WorkRef{}
	}
	var out WorkRef
	dest := []any{&out.RepoID, &out.Branch, &out.PRNumber, &out.StoryID, &out.SwarmTaskID, &out.WorkflowID, &out.Channel, &out.ReviewID, &out.Origin}
	for i, name := range names {
		if field, exists := selected[name]; exists {
			if json.Unmarshal(field, dest[i]) != nil {
				return WorkRef{}
			}
		}
	}
	return out
}
func (w *WorkRef) apply(event *Event) {
	if w == nil {
		return
	}
	put := func(value *string, destination *string) {
		if value != nil {
			*destination = *value
		}
	}
	put(w.RepoID, &event.RepoID)
	put(w.Branch, &event.Branch)
	if w.PRNumber != nil {
		event.PRNumber = strconv.FormatInt(*w.PRNumber, 10)
	}
	put(w.StoryID, &event.StoryID)
	put(w.SwarmTaskID, &event.SwarmTaskID)
	put(w.WorkflowID, &event.WorkflowID)
	put(w.Channel, &event.Channel)
	put(w.ReviewID, &event.ReviewID)
	put(w.Origin, &event.Origin)
}
func TrailToUsage(workspaceID, sessionID, provider string, trail activitymodel.TrailEvent) *Event {
	return TrailToUsageWithWork(workspaceID, sessionID, provider, trail, nil)
}
func TrailToUsageWithWork(workspaceID, sessionID, provider string, trail activitymodel.TrailEvent, work *WorkRef) *Event {
	switch trail.Kind {
	case activitymodel.TrailKindPrompt, activitymodel.TrailKindCommand, activitymodel.TrailKindSkill, activitymodel.TrailKindTool, activitymodel.TrailKindFile, activitymodel.TrailKindWeb, activitymodel.TrailKindSession, activitymodel.TrailKindOther:
	default:
		return nil
	}
	var detail map[string]any
	if trail.Detail != nil {
		value, err := sourceValue(*trail.Detail)
		if err == nil {
			detail, _ = value.(map[string]any)
		}
	}
	usage, _ := detail["usage"].(map[string]any)
	input, output := sourceAsU64(usage["input_tokens"]), sourceAsU64(usage["output_tokens"])
	read := max(sourceAsU64(usage["cache_read_input_tokens"]), sourceAsU64(usage["cache_read_tokens"]))
	write := max(sourceAsU64(usage["cache_creation_input_tokens"]), sourceAsU64(usage["cache_write_tokens"]))
	model, _ := detail["model"].(string)
	cost := sourceAsF64(detail["cost_usd"])
	if cost == 0 && (input > 0 || output > 0 || read > 0 || write > 0) {
		cost = pricing.EstimateCost(model, input, output, read, write)
	}
	event := &Event{WorkspaceID: workspaceID, SessionID: sessionID, Provider: provider, Model: model, Kind: string(trail.Kind), InputTokens: input, OutputTokens: output, CacheReadTokens: read, CacheWriteTokens: write, CostUSD: cost}
	work.apply(event)
	return event
}
