// Package retention performs only explicitly requested, cutoff-bounded SQLite
// retention. Constructors are inert and never discover or activate a profile.
package retention

import (
	"bytes"
	"encoding/json"
	"otto/internal/serdejson"
)

const (
	SettingKey                      = "data_retention"
	MinDays                   int64 = 7
	MinAuditLogDays           int64 = 30
	MinKeepPerItem            int64 = 50
	DefaultWorkEventsIdleDays int64 = 90
	DefaultReviewRetryDays    int64 = 14
	MinReviewRetryDays        int64 = 3
	MinNotificationsMaxRows   int64 = 500
	MinRoomMessagesKeep       int64 = 500
	MinRunHistoryDays         int64 = 14
	DefaultRunHistoryDays     int64 = 0
)

type Policy struct {
	Enabled                 bool  `json:"enabled"`
	WorkEventsDays          int64 `json:"work_events_days"`
	WorkEventsKeepPerItem   int64 `json:"work_events_keep_per_item"`
	WorkEventsIdleDays      int64 `json:"work_events_idle_days"`
	MCPAuditDays            int64 `json:"mcp_audit_days"`
	AuditLogDays            int64 `json:"audit_log_days"`
	ReviewRetryDays         int64 `json:"review_retry_days"`
	NotificationsReadDays   int64 `json:"notifications_read_days"`
	NotificationsUnreadDays int64 `json:"notifications_unread_days"`
	NotificationsMaxRows    int64 `json:"notifications_max_rows"`
	RoomMessagesKeepPerRoom int64 `json:"room_messages_keep_per_room"`
	RunHistoryDays          int64 `json:"run_history_days"`
}
type RetentionPolicy = Policy

func DefaultPolicy() Policy {
	return Policy{true, 30, 500, DefaultWorkEventsIdleDays, 90, 90, DefaultReviewRetryDays, 30, 90, 5000, 0, DefaultRunHistoryDays}
}
func (p Policy) Clamped() Policy {
	p.WorkEventsDays = max(p.WorkEventsDays, MinDays)
	p.WorkEventsKeepPerItem = max(p.WorkEventsKeepPerItem, MinKeepPerItem)
	p.WorkEventsIdleDays = max(p.WorkEventsIdleDays, p.WorkEventsDays)
	p.MCPAuditDays = max(p.MCPAuditDays, MinDays)
	p.AuditLogDays = max(p.AuditLogDays, MinAuditLogDays)
	p.ReviewRetryDays = max(p.ReviewRetryDays, MinReviewRetryDays)
	p.NotificationsReadDays = max(p.NotificationsReadDays, MinDays)
	p.NotificationsUnreadDays = max(p.NotificationsUnreadDays, p.NotificationsReadDays)
	p.NotificationsMaxRows = max(p.NotificationsMaxRows, MinNotificationsMaxRows)
	if p.RoomMessagesKeepPerRoom <= 0 {
		p.RoomMessagesKeepPerRoom = 0
	} else {
		p.RoomMessagesKeepPerRoom = max(p.RoomMessagesKeepPerRoom, MinRoomMessagesKeep)
	}
	if p.RunHistoryDays <= 0 {
		p.RunHistoryDays = 0
	} else {
		p.RunHistoryDays = max(p.RunHistoryDays, MinRunHistoryDays)
	}
	return p
}
func (p *Policy) UnmarshalJSON(raw []byte) error {
	v := DefaultPolicy()
	targets := map[string]any{"enabled": &v.Enabled, "work_events_days": &v.WorkEventsDays, "work_events_keep_per_item": &v.WorkEventsKeepPerItem, "work_events_idle_days": &v.WorkEventsIdleDays, "mcp_audit_days": &v.MCPAuditDays, "audit_log_days": &v.AuditLogDays, "review_retry_days": &v.ReviewRetryDays, "notifications_read_days": &v.NotificationsReadDays, "notifications_unread_days": &v.NotificationsUnreadDays, "notifications_max_rows": &v.NotificationsMaxRows, "room_messages_keep_per_room": &v.RoomMessagesKeepPerRoom, "run_history_days": &v.RunHistoryDays}
	names := []string{"enabled", "work_events_days", "work_events_keep_per_item", "work_events_idle_days", "mcp_audit_days", "audit_log_days", "review_retry_days", "notifications_read_days", "notifications_unread_days", "notifications_max_rows", "room_messages_keep_per_room", "run_history_days"}
	fields := make([]serdejson.Field, 0, len(names))
	for _, name := range names {
		kind := serdejson.Int64
		if name == "enabled" {
			kind = serdejson.Bool
		}
		fields = append(fields, serdejson.Field{Name: name, Kind: kind, Default: true})
	}
	values, e := serdejson.Parse(raw, serdejson.Schema{Name: "RetentionPolicy", Fields: fields})
	if e != nil {
		return e
	}
	for name, value := range values {
		if err := json.Unmarshal(value, targets[name]); err != nil {
			return err
		}
	}
	*p = v
	return nil
}

// FromSetting mirrors from_value: validate the complete Value (including unknown
// fields), collapse object duplicates before typed dispatch, then default on any
// malformed typed policy. The master switch is never inferred from zero fields.
func FromSetting(raw json.RawMessage) Policy {
	fallback := DefaultPolicy()
	if raw == nil {
		return fallback.Clamped()
	}
	if _, e := serdejson.ParseValue(raw); e != nil {
		return fallback.Clamped()
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		var value map[string]json.RawMessage
		if json.Unmarshal(raw, &value) != nil {
			return fallback.Clamped()
		}
		raw, _ = json.Marshal(value)
	}
	var p Policy
	if e := json.Unmarshal(raw, &p); e != nil {
		return fallback.Clamped()
	}
	return p.Clamped()
}

type RunHistoryReport struct{ OttoRuns, OttoRunEvents, SwarmRuns, SwarmMessages, GoalLoopIterations uint64 }

func (r RunHistoryReport) Total() uint64 {
	return r.OttoRuns + r.OttoRunEvents + r.SwarmRuns + r.SwarmMessages + r.GoalLoopIterations
}

type Report struct {
	WorkEvents, MCPToolCalls, MCPCallLog, AuditLog, ReviewAgentPrompts, ReviewDiffs, Notifications, RoomMessages uint64
	RunHistory                                                                                                   RunHistoryReport
}
type RetentionReport = Report

func (r Report) Total() uint64 {
	return r.WorkEvents + r.MCPToolCalls + r.MCPCallLog + r.AuditLog + r.ReviewAgentPrompts + r.ReviewDiffs + r.Notifications + r.RoomMessages + r.RunHistory.Total()
}
