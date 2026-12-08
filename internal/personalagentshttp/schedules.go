package personalagentshttp

import (
	"context"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/httpjson"
	"otto/internal/personalagentsrepo"
	"strings"
)

func checkPermission(p *string) error {
	if p == nil || *p == "directed" || *p == "read_only" {
		return nil
	}
	return invalid(fmt.Sprintf("schedule permission must be read_only or directed (got '%s')", *p))
}
func (h *Handler) refreshNext(ctx context.Context, s personalagentsrepo.PersonalAgentSchedule) {
	var next *string
	if n := cadence.NextRun(s.Schedule, chronotime.Now(), cadence.TaskTZ(s.Timezone)); n != nil {
		v := n.RFC3339()
		next = &v
	}
	_ = h.o.Agents.SetScheduleRuntime(ctx, s.ID, nil, next)
}
func (h *Handler) scheduleRoute(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	repo := h.o.Agents
	id := p["id"]
	switch op {
	case "list-schedules":
		if _, e := h.load(ctx, a, id, auth.Viewer); e != nil {
			return nil, e, false
		}
		v, e := repo.ListSchedules(ctx, id)
		return v, e, false
	case "create-schedule":
		m, ok := decode(w, r, createScheduleSchema)
		if !ok {
			return nil, nil, true
		}
		agent, e := h.load(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		directive := stringValue(m, "directive", "")
		permission := httpString(m, "permission")
		changed := []string{}
		if strings.TrimSpace(directive) != "" {
			changed = append(changed, "schedule directive")
		}
		if permission != nil && *permission != "directed" {
			changed = append(changed, "schedule permission")
		}
		if e = h.requireOwner(ctx, a, agent, changed); e != nil {
			return nil, e, false
		}
		if e = cadence.Validate(m["schedule"]); e != nil {
			return nil, e, false
		}
		timezone := stringValue(m, "timezone", "UTC")
		if e = checkTimezone(timezone); e != nil {
			return nil, e, false
		}
		if e = checkPermission(permission); e != nil {
			return nil, e, false
		}
		perm := "directed"
		if permission != nil {
			perm = *permission
		}
		v, e := repo.CreateScheduleOnce(ctx, personalagentsrepo.NewAgentSchedule{AgentID: id, Schedule: m["schedule"], Timezone: timezone, Directive: directive, Enabled: boolValue(m, "enabled", true)}, httpString(m, "idempotency_key"), perm)
		if e != nil {
			return nil, e, false
		}
		h.refreshNext(ctx, v)
		v, e = repo.GetSchedule(ctx, v.ID)
		return v, e, false
	case "update-schedule":
		m, ok := decode(w, r, updateScheduleSchema)
		if !ok {
			return nil, nil, true
		}
		sid := p["schedule_id"]
		old, e := repo.GetSchedule(ctx, sid)
		if e != nil {
			return nil, e, false
		}
		agent, e := h.load(ctx, a, old.AgentID, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		directive := httpString(m, "directive")
		permission := httpString(m, "permission")
		changed := []string{}
		if directive != nil && *directive != old.Directive {
			changed = append(changed, "schedule directive")
		}
		if permission != nil && *permission != old.Permission {
			changed = append(changed, "schedule permission")
		}
		if e = h.requireOwner(ctx, a, agent, changed); e != nil {
			return nil, e, false
		}
		spec := optionalRaw(m, "schedule")
		timezone := httpString(m, "timezone")
		if spec != nil {
			if e = cadence.Validate(*spec); e != nil {
				return nil, e, false
			}
		}
		if timezone != nil {
			if e = checkTimezone(*timezone); e != nil {
				return nil, e, false
			}
		}
		if e = checkPermission(permission); e != nil {
			return nil, e, false
		}
		if permission != nil {
			if e = repo.SetSchedulePermission(ctx, sid, *permission); e != nil {
				return nil, e, false
			}
		}
		enabled := httpjson.BoolField(m, "enabled")
		rearm := cadence.Rearms(old.Enabled, enabled, old.Schedule, spec, old.Timezone, timezone)
		reset := cadence.RearmsOnce(old.Schedule, spec)
		var stamp *string
		if rearm || reset {
			s := chronotime.Now().RFC3339()
			stamp = &s
		}
		v, e := repo.UpdateSchedule(ctx, sid, personalagentsrepo.AgentSchedulePatch{Schedule: spec, Timezone: timezone, Directive: directive, Enabled: enabled, RearmAt: stamp, ResetOnce: reset})
		if e != nil {
			return nil, e, false
		}
		if spec != nil || timezone != nil || rearm {
			h.refreshNext(ctx, v)
		}
		v, e = repo.GetSchedule(ctx, sid)
		return v, e, false
	case "delete-schedule":
		sid := p["schedule_id"]
		s, e := repo.GetSchedule(ctx, sid)
		if e != nil {
			return nil, e, false
		}
		if _, e = h.load(ctx, a, s.AgentID, auth.Editor); e != nil {
			return nil, e, false
		}
		if e = repo.DeleteSchedule(ctx, sid); e != nil {
			return nil, e, false
		}
		return okObject(), nil, false
	}
	panic("unmatched personal agent schedule operation")
}
