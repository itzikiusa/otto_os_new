package sessiontranscripthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
)

var importSchema = httpjson.Schema{Name: "HistoryImportReq", Fields: []httpjson.Field{{Name: "provider", Kind: httpjson.String, Required: true}, {Name: "transcript_path", Kind: httpjson.String, Required: true}}}

func (h *handler) historyImport(w http.ResponseWriter, r *http.Request, a auth.Context, workspace, provider, path string) {
	if e := h.o.Policy.Workspace(r.Context(), a, workspace, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	resolved, e := h.confineHistory(path)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.historyPathGate(r.Context(), a, workspace, resolved.path); e != nil {
		problem(w, r, e)
		return
	}
	if p := transcript.ParseProvider(provider); p != nil && *p != resolved.provider {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "provider does not match the transcript location"})
		return
	}
	peek, e := transcript.PeekFile(resolved.provider, resolved.path)
	if e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "read transcript: " + e.Error()})
		return
	}
	if peek.ProviderSessionID == nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "transcript carries no session id"})
		return
	}
	existing, e := h.o.Sessions.FindByProviderSession(r.Context(), *peek.ProviderSessionID)
	if e != nil {
		problem(w, r, e)
		return
	}
	if existing != nil {
		if existing.WorkspaceID != workspace {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "this conversation already belongs to a session in another workspace"})
			return
		}
		_ = h.o.Sessions.SetTranscriptPath(r.Context(), existing.ID, resolved.path)
		write(w, r, 200, existing)
		return
	}
	ws, e := h.o.Sessions.Workspace(r.Context(), workspace)
	if e != nil {
		problem(w, r, e)
		return
	}
	title := "Imported " + string(resolved.provider) + " session"
	if peek.Title != nil {
		title = *peek.Title
	} else if peek.FirstPrompt != nil {
		title = transcript.Clip(*peek.FirstPrompt, 80)
	}
	cwd := ws.RootPath
	if peek.CWD != nil {
		cwd = *peek.CWD
	}
	session, e := h.o.Sessions.Create(r.Context(), sessionsrepo.NewSession{WorkspaceID: workspace, Kind: sessionmodel.Agent, Provider: string(resolved.provider), Title: title, CWD: cwd, ProviderSessionID: peek.ProviderSessionID, CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{"imported_from":"history","title_source":"provider"}`)})
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Sessions.UpdateStatus(r.Context(), session.ID, sessionmodel.Reconnectable); e != nil {
		problem(w, r, e)
		return
	}
	_ = h.o.Sessions.SetTranscriptPath(r.Context(), session.ID, resolved.path)
	session, e = h.o.Sessions.Get(r.Context(), session.ID)
	if e != nil {
		problem(w, r, e)
		return
	}
	_, _ = h.o.Events.Publish(events.SessionCreated{Session: session})
	write(w, r, 200, session)
}
