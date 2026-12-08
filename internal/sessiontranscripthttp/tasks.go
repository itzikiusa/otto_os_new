package sessiontranscripthttp

import (
	"net/http"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/agenttasksnudge"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/transcript"
)

var taskSchema = httpjson.Schema{Name: "CreateAgentTaskReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Required: true}, {Name: "description", Kind: httpjson.String, Nullable: true, Default: true}}}

func (h *handler) createTask(w http.ResponseWriter, r *http.Request, a auth.Context, id, title string, description *string) {
	session, e := h.sessionGate(r.Context(), a, id, auth.Editor)
	if e != nil {
		problem(w, r, e)
		return
	}
	if !agenttasksnudge.Nudgeable(session) {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "board tasks can only be added to claude/codex agent sessions"})
		return
	}
	if h.o.Manager.IsLive(id) && !h.o.Nudge.AgentRunning(r.Context(), session) {
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "agent not running in this terminal"})
		return
	}
	title = agenttasksnudge.SanitizePromptText(title)
	if title == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "title is required"})
		return
	}
	if len([]rune(title)) > 500 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "title is too long (500 chars max)"})
		return
	}
	if description != nil {
		d := agenttasksnudge.SanitizePromptText(*description)
		description = nil
		if d != "" {
			chars := []rune(d)
			if len(chars) > 4000 {
				chars = chars[:4000]
			}
			d = string(chars)
			description = &d
		}
	}
	task, e := h.o.Activity.InsertUserTask(r.Context(), id, session.WorkspaceID, title, description)
	if e != nil {
		problem(w, r, e)
		return
	}
	if tasks, e := h.o.Activity.ListTasks(r.Context(), id); e == nil {
		_, _ = h.o.Events.Publish(events.TasksUpdated{WorkspaceID: session.WorkspaceID, SessionID: id, Tasks: tasks})
	}
	if event, e := h.o.Activity.AppendTrail(r.Context(), activityrepo.NewTrail{SessionID: id, WorkspaceID: session.WorkspaceID, Source: activitymodel.TrailSourceUser, Kind: activitymodel.TrailKindTask, Level: activitymodel.TrailLevelInfo, Summary: "Board task added: " + transcript.Clip(title, 120)}); e == nil {
		_, _ = h.o.Events.Publish(events.TrailAppended{WorkspaceID: session.WorkspaceID, SessionID: id, Event: event})
	}
	h.o.Nudge.ScheduleSession(id)
	h.o.Nudge.Wake()
	write(w, r, 200, task)
}
