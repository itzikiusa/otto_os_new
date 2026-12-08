package personalagentshttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/personalagentsrepo"
	"strings"
	"time"
)

const (
	routineLabelMaxRunes = 48
	routineNextRunsLimit = 3
	slackAsMeMark        = "[Deliver: post the result to Slack as the user"
	rfc3339OffsetLayout  = "2006-01-02T15:04:05-07:00"
)

func (h *Handler) routinesRoute(_ http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	agent, e := h.load(ctx, a, p["id"], auth.Viewer)
	if e != nil {
		return nil, e, false
	}
	schedules, e := h.o.Agents.ListSchedules(ctx, agent.ID)
	if e != nil {
		return nil, e, false
	}
	deliveries := h.scheduleDeliveries(ctx, agent.ID)
	tzName, userLoc := localTimezone()
	now := chronotime.Now()
	items := make([]*orderedjson.Object, 0, len(schedules))
	for i := range schedules {
		s := schedules[i]
		items = append(items, routineView(agent, s, deliveries[s.ID], userLoc, now))
	}
	return object(
		"agent", object("id", agent.ID, "name", agent.Name, "enabled", agent.Enabled),
		"user_timezone", tzName,
		"routines", items,
	), nil, false
}

func routineView(agent personalagentsrepo.PersonalAgent, s personalagentsrepo.PersonalAgentSchedule, rawDelivery json.RawMessage, userLoc *time.Location, now chronotime.Time) *orderedjson.Object {
	return object(
		"id", s.ID,
		"agent_id", agent.ID,
		"agent_name", agent.Name,
		"name", routineLabel(s.Directive),
		"instruction", s.Directive,
		"schedule", s.Schedule,
		"timezone", s.Timezone,
		"enabled", s.Enabled && agent.Enabled,
		"paused", !s.Enabled,
		"agent_paused", !agent.Enabled,
		"permission", s.Permission,
		"deliver", deliverOf(s, rawDelivery),
		"last_run_at", s.LastRunAt,
		"next_runs", routineNextRuns(s, agent.Enabled, userLoc, now),
	)
}

// routineLabel returns the first non-empty line without markdown heading marks,
// cut at a word boundary to at most 48 runes ("Routine" when empty).
func routineLabel(directive string) string {
	first := ""
	for _, line := range strings.Split(directive, "\n") {
		trimmed := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(strings.TrimSuffix(line, "\r")), "#"))
		if trimmed != "" {
			first = trimmed
			break
		}
	}
	if first == "" {
		return "Routine"
	}
	runes := []rune(first)
	if len(runes) <= routineLabelMaxRunes {
		return first
	}
	cut := string(runes[:routineLabelMaxRunes])
	if idx := strings.LastIndexByte(cut, ' '); idx > routineLabelMaxRunes/2 {
		cut = cut[:idx]
	}
	return strings.TrimRight(cut, ",;: ") + "…"
}

func deliverOf(s personalagentsrepo.PersonalAgentSchedule, rawDelivery json.RawMessage) *orderedjson.Object {
	if len(rawDelivery) > 0 {
		var d map[string]any
		if json.Unmarshal(rawDelivery, &d) == nil && d != nil {
			if ch, ok := d["slack_as_me_channel"].(string); ok {
				return object("type", "slack", "channel", ch, "as", "me")
			}
			if kind, ok := d["type"].(string); ok && kind == "slack" {
				return object("type", "slack", "channel", d["chat_id"], "as", "bot")
			}
		}
	}
	if strings.Contains(s.Directive, slackAsMeMark) {
		return object("type", "slack", "as", "me")
	}
	return object("type", "chat")
}

// scheduleDeliveries reads optional personal_agent_schedules.delivery_json when
// present (e.g. adopted 0.7.10 / 0203+ SQLite profiles) without requiring a
// schema migration on 0112..0199 profiles.
func (h *Handler) scheduleDeliveries(ctx context.Context, agentID string) map[string]json.RawMessage {
	rows, e := h.store.Reader.QueryContext(ctx, "PRAGMA table_info(personal_agent_schedules)")
	if e != nil {
		return nil
	}
	hasDelivery := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk) == nil && name == "delivery_json" {
			hasDelivery = true
		}
	}
	_ = rows.Close()
	if !hasDelivery {
		return nil
	}
	drows, e := h.store.Reader.QueryContext(ctx, "SELECT id, delivery_json FROM personal_agent_schedules WHERE agent_id = ?", agentID)
	if e != nil {
		return nil
	}
	defer func() { _ = drows.Close() }()
	out := map[string]json.RawMessage{}
	for drows.Next() {
		var id string
		var raw sql.NullString
		if drows.Scan(&id, &raw) == nil && raw.Valid && strings.TrimSpace(raw.String) != "" {
			out[id] = json.RawMessage(raw.String)
		}
	}
	return out
}

func routineNextRuns(s personalagentsrepo.PersonalAgentSchedule, agentEnabled bool, userLoc *time.Location, now chronotime.Time) []string {
	out := make([]string, 0, routineNextRunsLimit)
	if !s.Enabled || !agentEnabled {
		return out
	}
	zone := cadence.TaskTZ(s.Timezone)
	at := now
	remaining := routineNextRunsLimit
	if s.NextRunAt != nil && strings.TrimSpace(*s.NextRunAt) != "" {
		raw := strings.TrimSpace(*s.NextRunAt)
		if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			if first, err := chronotime.FromTime(parsed); err == nil {
				out = append(out, formatRFC3339Offset(parsed))
				at = first
				remaining--
			}
		} else if first, err := chronotime.ParseRFC3339(raw); err == nil {
			out = append(out, first.RFC3339())
			at = first
			remaining--
		}
	}
	for i := 0; i < remaining; i++ {
		next := cadence.NextRun(s.Schedule, at, zone)
		if next == nil || !next.After(at) {
			break
		}
		out = append(out, formatRFC3339Offset(time.Unix(next.Unix(), int64(next.Nanosecond())).In(userLoc)))
		at = *next
	}
	return out
}

func formatRFC3339Offset(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.Format(rfc3339OffsetLayout)
	}
	return t.Format("2006-01-02T15:04:05.999999999-07:00")
}

func localTimezone() (string, *time.Location) {
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" && tz != "Local" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return tz, loc
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(target, "zoneinfo/"); ok && name != "" {
			if loc, err := time.LoadLocation(name); err == nil {
				return name, loc
			}
		}
	}
	return "UTC", time.UTC
}
