package personalagentsrepo

import "otto/internal/serdejson"

var personalAgentSchema = serdejson.Schema{Name: "PersonalAgent", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "avatar", Kind: serdejson.String, Required: true}, {Name: "soul_md", Kind: serdejson.String, Required: true}, {Name: "provider", Kind: serdejson.String, Required: true}, {Name: "model", Kind: serdejson.String, Required: true}, {Name: "cwd", Kind: serdejson.String, Required: true}, {Name: "browser", Kind: serdejson.Bool, Required: true}, {Name: "delivery", Kind: serdejson.Value, Required: true, Nullable: true}, {Name: "enabled", Kind: serdejson.Bool, Required: true}, {Name: "chat_session_id", Kind: serdejson.String, Nullable: true}, {Name: "created_by", Kind: serdejson.String, Nullable: true}, {Name: "created_at", Kind: serdejson.String, Required: true}, {Name: "updated_at", Kind: serdejson.String, Required: true}}}

func (v *PersonalAgent) UnmarshalJSON(raw []byte) error {
	x := PersonalAgent{}
	if e := decodeTyped(raw, personalAgentSchema, map[string]any{"id": &x.ID, "workspace_id": &x.WorkspaceID, "name": &x.Name, "avatar": &x.Avatar, "soul_md": &x.SoulMD, "provider": &x.Provider, "model": &x.Model, "cwd": &x.CWD, "browser": &x.Browser, "delivery": &x.Delivery, "enabled": &x.Enabled, "chat_session_id": &x.ChatSessionID, "created_by": &x.CreatedBy, "created_at": &x.CreatedAt, "updated_at": &x.UpdatedAt}); e != nil {
		return e
	}
	x.Delivery = valueOrNull(string(x.Delivery))
	*v = x
	return nil
}

var personalAgentScheduleSchema = serdejson.Schema{Name: "PersonalAgentSchedule", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "agent_id", Kind: serdejson.String, Required: true}, {Name: "schedule", Kind: serdejson.Value, Required: true, Nullable: true}, {Name: "timezone", Kind: serdejson.String, Required: true}, {Name: "directive", Kind: serdejson.String, Required: true}, {Name: "enabled", Kind: serdejson.Bool, Required: true}, {Name: "last_run_at", Kind: serdejson.String, Nullable: true}, {Name: "next_run_at", Kind: serdejson.String, Nullable: true}, {Name: "armed_at", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "permission", Kind: serdejson.String, Default: true}, {Name: "created_at", Kind: serdejson.String, Required: true}, {Name: "updated_at", Kind: serdejson.String, Required: true}}}

func (v *PersonalAgentSchedule) UnmarshalJSON(raw []byte) error {
	x := PersonalAgentSchedule{Permission: "directed"}
	if e := decodeTyped(raw, personalAgentScheduleSchema, map[string]any{"id": &x.ID, "agent_id": &x.AgentID, "schedule": &x.Schedule, "timezone": &x.Timezone, "directive": &x.Directive, "enabled": &x.Enabled, "last_run_at": &x.LastRunAt, "next_run_at": &x.NextRunAt, "armed_at": &x.ArmedAt, "permission": &x.Permission, "created_at": &x.CreatedAt, "updated_at": &x.UpdatedAt}); e != nil {
		return e
	}
	x.Schedule = valueOrNull(string(x.Schedule))
	*v = x
	return nil
}

var personalAgentRunSchema = serdejson.Schema{Name: "PersonalAgentRun", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "agent_id", Kind: serdejson.String, Required: true}, {Name: "schedule_id", Kind: serdejson.String, Nullable: true}, {Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "status", Kind: serdejson.String, Required: true}, {Name: "trigger", Kind: serdejson.String, Required: true}, {Name: "started_at", Kind: serdejson.String, Required: true}, {Name: "finished_at", Kind: serdejson.String, Nullable: true}, {Name: "summary", Kind: serdejson.String, Required: true}, {Name: "report_path", Kind: serdejson.String, Nullable: true}, {Name: "report_rel", Kind: serdejson.String, Nullable: true}, {Name: "delivered", Kind: serdejson.Bool, Required: true}, {Name: "delivery_error", Kind: serdejson.String, Nullable: true}, {Name: "error", Kind: serdejson.String, Nullable: true}, {Name: "session_id", Kind: serdejson.String, Nullable: true}, {Name: "report_hash", Kind: serdejson.String, Nullable: true}, {Name: "attempts", Kind: serdejson.Int64, Required: true}, {Name: "skipped_delivery", Kind: serdejson.Bool, Required: true}, {Name: "mode", Kind: serdejson.String, Default: true}, {Name: "goal_id", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "read_only", Kind: serdejson.Bool, Default: true}, {Name: "created_at", Kind: serdejson.String, Required: true}}}

func (v *PersonalAgentRun) UnmarshalJSON(raw []byte) error {
	x := PersonalAgentRun{Mode: "directed"}
	if e := decodeTyped(raw, personalAgentRunSchema, map[string]any{"id": &x.ID, "agent_id": &x.AgentID, "schedule_id": &x.ScheduleID, "workspace_id": &x.WorkspaceID, "status": &x.Status, "trigger": &x.Trigger, "started_at": &x.StartedAt, "finished_at": &x.FinishedAt, "summary": &x.Summary, "report_path": &x.ReportPath, "report_rel": &x.ReportRel, "delivered": &x.Delivered, "delivery_error": &x.DeliveryError, "error": &x.Error, "session_id": &x.SessionID, "report_hash": &x.ReportHash, "attempts": &x.Attempts, "skipped_delivery": &x.SkippedDelivery, "mode": &x.Mode, "goal_id": &x.GoalID, "read_only": &x.ReadOnly, "created_at": &x.CreatedAt}); e != nil {
		return e
	}
	*v = x
	return nil
}

var agentRoomSchema = serdejson.Schema{Name: "AgentRoom", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "created_by", Kind: serdejson.String, Nullable: true}, {Name: "created_at", Kind: serdejson.String, Required: true}, {Name: "updated_at", Kind: serdejson.String, Required: true}}}

func (v *AgentRoom) UnmarshalJSON(raw []byte) error {
	x := AgentRoom{}
	if e := decodeTyped(raw, agentRoomSchema, map[string]any{"id": &x.ID, "workspace_id": &x.WorkspaceID, "name": &x.Name, "created_by": &x.CreatedBy, "created_at": &x.CreatedAt, "updated_at": &x.UpdatedAt}); e != nil {
		return e
	}
	*v = x
	return nil
}

var agentRoomMessageSchema = serdejson.Schema{Name: "AgentRoomMessage", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "room_id", Kind: serdejson.String, Required: true}, {Name: "author_kind", Kind: serdejson.String, Required: true}, {Name: "author_id", Kind: serdejson.String, Required: true}, {Name: "text", Kind: serdejson.String, Required: true}, {Name: "created_at", Kind: serdejson.String, Required: true}}}

func (v *AgentRoomMessage) UnmarshalJSON(raw []byte) error {
	x := AgentRoomMessage{}
	if e := decodeTyped(raw, agentRoomMessageSchema, map[string]any{"id": &x.ID, "room_id": &x.RoomID, "author_kind": &x.AuthorKind, "author_id": &x.AuthorID, "text": &x.Text, "created_at": &x.CreatedAt}); e != nil {
		return e
	}
	*v = x
	return nil
}

var roomActivitySchema = serdejson.Schema{Name: "RoomActivity", Fields: []serdejson.Field{{Name: "message_count", Kind: serdejson.Int64, Required: true}, {Name: "last_message_at", Kind: serdejson.String, Nullable: true}}}

func (v *RoomActivity) UnmarshalJSON(raw []byte) error {
	x := RoomActivity{}
	if e := decodeTyped(raw, roomActivitySchema, map[string]any{"message_count": &x.MessageCount, "last_message_at": &x.LastMessageAt}); e != nil {
		return e
	}
	*v = x
	return nil
}
