package personalagentsrepo

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strings"
)

const scheduleColumns = `schedule_generation,admission_generation,id,agent_id,schedule_json,timezone,directive,enabled,last_run_at,next_run_at,armed_at,permission,created_at,updated_at`

type fallbackText struct {
	value    *string
	fallback string
}

func (s fallbackText) Scan(v any) error {
	*s.value = s.fallback
	var parsed string
	if txt(&parsed).Scan(v) == nil {
		*s.value = parsed
	}
	return nil
}

type fallbackInteger struct{ value *int64 }

func (i fallbackInteger) Scan(v any) error {
	*i.value = 0
	if n, ok := v.(int64); ok {
		*i.value = n
	}
	return nil
}

type fallbackOptional struct{ value **string }

func (s fallbackOptional) Scan(v any) error { *s.value = nil; _ = opt(s.value).Scan(v); return nil }
func scanSchedule(row scanner) (PersonalAgentSchedule, error) {
	var s PersonalAgentSchedule
	var enabled int64
	var raw string
	e := row.Scan(integer{&s.ScheduleGeneration}, integer{&s.AdmissionGeneration}, txt(&s.ID), txt(&s.AgentID), txt(&raw), txt(&s.Timezone), txt(&s.Directive), integer{&enabled}, opt(&s.LastRunAt), opt(&s.NextRunAt), opt(&s.ArmedAt), fallbackText{&s.Permission, "directed"}, txt(&s.CreatedAt), txt(&s.UpdatedAt))
	s.Enabled = enabled != 0
	s.Schedule = valueOrNull(raw)
	return s, e
}

// Value equality ignores object insertion order but preserves the source's
// integer-versus-float Number distinction after materialization.
func equalValue(a, b any) bool {
	switch x := a.(type) {
	case *orderedjson.Object:
		y, ok := b.(*orderedjson.Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		same := true
		x.Range(func(k string, v any) bool { w, ok := y.Get(k); same = ok && equalValue(v, w); return same })
		return same
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i, v := range x {
			if !equalValue(v, y[i]) {
				return false
			}
		}
		return true
	default:
		aa, e := orderedjson.Marshal(a)
		bb, f := orderedjson.Marshal(b)
		return e == nil && f == nil && string(aa) == string(bb)
	}
}
func equalJSON(a, b json.RawMessage) bool {
	if a == nil {
		a = json.RawMessage("null")
	}
	if b == nil {
		b = json.RawMessage("null")
	}
	x, e := orderedjson.Decode(a)
	y, f := orderedjson.Decode(b)
	return e == nil && f == nil && equalValue(x, y)
}
func (r *Repo) CreateSchedule(ctx context.Context, s NewAgentSchedule) (PersonalAgentSchedule, error) {
	return r.CreateScheduleOnce(ctx, s, nil, "directed")
}
func (r *Repo) CreateScheduleOnce(ctx context.Context, s NewAgentSchedule, key *string, permission string) (PersonalAgentSchedule, error) {
	if key != nil {
		bad := len(*key) == 0 || len(*key) > 128
		for _, b := range []byte(*key) {
			bad = bad || b > 127
		}
		if bad {
			return PersonalAgentSchedule{}, core.Error{Kind: core.Invalid, Detail: "idempotency_key must contain 1–128 ASCII characters"}
		}
	}
	id, now := core.NewID(), stamp()
	raw, e := compact(s.Schedule)
	if e != nil {
		return PersonalAgentSchedule{}, e
	}
	_, e = r.store.Writer.ExecContext(ctx, `INSERT INTO personal_agent_schedules(id,agent_id,schedule_json,timezone,directive,enabled,created_at,updated_at,armed_at,request_key,permission)VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(agent_id,request_key) DO NOTHING`, id, s.AgentID, raw, s.Timezone, s.Directive, s.Enabled, now, now, now, key, permission)
	if e != nil {
		return PersonalAgentSchedule{}, dbError("create personal agent schedule", e)
	}
	var out PersonalAgentSchedule
	if key != nil {
		out, e = scanSchedule(r.store.Reader.QueryRowContext(ctx, "SELECT "+scheduleColumns+" FROM personal_agent_schedules WHERE agent_id=? AND request_key=?", s.AgentID, *key))
		e = dbError("schedule retry", e)
	} else {
		out, e = r.GetSchedule(ctx, id)
	}
	if e != nil {
		return out, e
	}
	if !equalJSON(out.Schedule, s.Schedule) || out.Timezone != s.Timezone || out.Directive != s.Directive || out.Permission != permission {
		return out, core.Error{Kind: core.Conflict, Detail: "idempotency_key was already used for different schedule settings"}
	}
	return out, nil
}
func (r *Repo) GetSchedule(ctx context.Context, id string) (PersonalAgentSchedule, error) {
	s, e := scanSchedule(r.store.Reader.QueryRowContext(ctx, "SELECT "+scheduleColumns+" FROM personal_agent_schedules WHERE id=?", id))
	return s, dbError("personal agent schedule not found", e)
}
func (r *Repo) ListSchedules(ctx context.Context, id string) ([]PersonalAgentSchedule, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+scheduleColumns+" FROM personal_agent_schedules WHERE agent_id=? ORDER BY created_at ASC", id)
	if e != nil {
		return nil, dbError("list personal agent schedules", e)
	}
	defer rows.Close()
	out := []PersonalAgentSchedule{}
	for rows.Next() {
		s, e := scanSchedule(rows)
		if e != nil {
			return nil, dbError("list personal agent schedules", e)
		}
		out = append(out, s)
	}
	return out, dbError("list personal agent schedules", rows.Err())
}
func (r *Repo) ListEnabledSchedules(ctx context.Context) ([]EnabledSchedule, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT s."+strings.ReplaceAll(scheduleColumns, ",", ",s.")+` FROM personal_agent_schedules s JOIN personal_agents a ON a.id=s.agent_id JOIN workspaces w ON w.id=a.workspace_id WHERE s.enabled=1 AND a.enabled=1 AND w.archived=0`)
	if e != nil {
		return nil, dbError("list enabled personal agent schedules", e)
	}
	schedules := []PersonalAgentSchedule{}
	hadRows := false
	for rows.Next() {
		hadRows = true
		s, e := scanSchedule(rows)
		if e == nil {
			schedules = append(schedules, s)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, dbError("list enabled personal agent schedules", e)
	}
	out := []EnabledSchedule{}
	if !hadRows {
		return out, nil
	}
	rows, e = r.store.Reader.QueryContext(ctx, "SELECT a."+strings.ReplaceAll(agentColumns, ",", ",a.")+` FROM personal_agents a JOIN workspaces w ON w.id=a.workspace_id WHERE a.enabled=1 AND w.archived=0 AND EXISTS(SELECT 1 FROM personal_agent_schedules s WHERE s.agent_id=a.id AND s.enabled=1)`)
	if e != nil {
		return nil, dbError("list enabled personal agents", e)
	}
	agents := map[string]PersonalAgent{}
	for rows.Next() {
		a, e := scanAgent(rows)
		if e == nil {
			agents[a.ID] = a
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, dbError("list enabled personal agents", e)
	}
	for _, s := range schedules {
		if a, ok := agents[s.AgentID]; ok {
			out = append(out, EnabledSchedule{s, a})
		}
	}
	return out, nil
}
func (r *Repo) UpdateSchedule(ctx context.Context, id string, p AgentSchedulePatch) (PersonalAgentSchedule, error) {
	var raw *string
	if p.Schedule != nil {
		s, e := compact(*p.Schedule)
		if e != nil {
			return PersonalAgentSchedule{}, e
		}
		raw = &s
	}
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET schedule_json=COALESCE(?,schedule_json),timezone=COALESCE(?,timezone),directive=COALESCE(?,directive),enabled=COALESCE(?,enabled),armed_at=COALESCE(?,armed_at),last_run_at=CASE WHEN ? THEN NULL ELSE last_run_at END,updated_at=? WHERE id=?`, raw, p.Timezone, p.Directive, p.Enabled, p.RearmAt, p.RearmAt != nil && p.ResetOnce, stamp(), id)
	if e != nil {
		return PersonalAgentSchedule{}, dbError("update personal agent schedule", e)
	}
	return r.GetSchedule(ctx, id)
}
func (r *Repo) DeleteSchedule(ctx context.Context, id string) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM personal_agent_schedules WHERE id=?`, id)
	return dbError("delete personal agent schedule", e)
}
func (r *Repo) RearmSchedule(ctx context.Context, id, at string, resetOnce bool) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET armed_at=?,last_run_at=CASE WHEN ? THEN NULL ELSE last_run_at END WHERE id=?`, at, resetOnce, id)
	return dbError("rearm personal agent schedule", e)
}
func (r *Repo) RearmAgentSchedules(ctx context.Context, id, at string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET armed_at=? WHERE agent_id=?`, at, id)
	return dbError("rearm personal agent schedules", e)
}
func (r *Repo) SetScheduleRuntime(ctx context.Context, id string, last, next *string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET last_run_at=COALESCE(?,last_run_at),next_run_at=?,updated_at=? WHERE id=?`, last, next, stamp(), id)
	return dbError("set personal agent schedule runtime", e)
}
func (r *Repo) SettleCapturedSchedule(ctx context.Context, s PersonalAgentSchedule, now string, next *string) (bool, error) {
	v, _ := orderedjson.Decode(s.Schedule)
	var cadence any
	if o, ok := v.(*orderedjson.Object); ok {
		cadence, _ = o.Get("cadence")
	}
	once, cadenceIsString := cadence.(string)
	result, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET last_run_at=?,next_run_at=?,enabled=CASE WHEN ? THEN 0 ELSE enabled END,updated_at=? WHERE id=? AND schedule_generation=?`, now, next, cadenceIsString && once == "once", stamp(), s.ID, s.ScheduleGeneration)
	if e != nil {
		return false, dbError("settle personal agent schedule generation", e)
	}
	n, e := result.RowsAffected()
	return n == 1, dbError("settle personal agent schedule generation", e)
}
func (r *Repo) SetSchedulePermission(ctx context.Context, id, permission string) error {
	if permission != "read_only" && permission != "directed" {
		return core.Error{Kind: core.Invalid, Detail: "schedule permission must be read_only or directed, got " + permission}
	}
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agent_schedules SET permission=? WHERE id=?`, permission, id)
	return dbError("set personal agent schedule permission", e)
}
