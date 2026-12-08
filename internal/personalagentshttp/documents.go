package personalagentshttp

import (
	"net/http"
	"os"
	"otto/internal/assistantdocs"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func (h *Handler) documentRoute(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	id := p["id"]
	role := auth.Viewer
	var content, version string
	if strings.HasPrefix(op, "save-") {
		m, ok := decode(w, r, saveDocumentSchema)
		if !ok {
			return nil, nil, true
		}
		content = stringValue(m, "content", "")
		version = stringValue(m, "version", "")
		role = auth.Editor
	}
	agent, e := h.load(ctx, a, id, role)
	if e != nil {
		return nil, e, false
	}
	switch op {
	case "read-memory", "save-memory":
		if op == "save-memory" {
			if e = h.requireOwner(ctx, a, agent, []string{"memory"}); e != nil {
				return nil, e, false
			}
		}
		root, e := h.o.Engine.AgentDirectory(agent)
		if e != nil {
			return nil, e, false
		}
		if op == "read-memory" {
			v, e := assistantdocs.ReadMemory(root)
			return v, e, false
		}
		v, e := assistantdocs.SaveMemory(root, version, content)
		return v, e, false
	case "read-context":
		content, version, e := h.o.Agents.Context(ctx, id)
		if e != nil {
			return nil, e, false
		}
		return assistantdocs.AgentDocument{Content: content, Version: version, Exists: version != "missing"}, nil, false
	case "save-context":
		if e = h.requireOwner(ctx, a, agent, []string{"context"}); e != nil {
			return nil, e, false
		}
		v, e := h.o.Agents.SaveContext(ctx, id, version, content)
		if e != nil {
			return nil, e, false
		}
		return assistantdocs.AgentDocument{Content: content, Version: v, Exists: true}, nil, false
	}
	panic("unmatched personal agent document operation")
}
func (h *Handler) report(w http.ResponseWriter, r *http.Request, a auth.Context, id string) (any, error, bool) {
	run, e := h.o.Agents.GetRun(r.Context(), id)
	if e != nil {
		return nil, e, false
	}
	if e = h.o.Policy.roles.Check(r.Context(), a.EffectiveUser, run.WorkspaceID, auth.Viewer); e != nil {
		return nil, e, false
	}
	if run.ReportRel == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "no report for this run"}, false
	}
	root := transcript.JoinPath(h.o.DataDir, "personal")
	candidate := transcript.JoinPath(root, *run.ReportRel)
	canonicalRoot, e := filepath.EvalSymlinks(root)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "reports root: " + e.Error()}, false
	}
	canonical, e := filepath.EvalSymlinks(candidate)
	if e != nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "report file missing"}, false
	}
	if canonical != canonicalRoot && !strings.HasPrefix(canonical, strings.TrimRight(canonicalRoot, "/")+"/") {
		return nil, forbidden("report path escapes the reports root"), false
	}
	raw, e := os.ReadFile(canonical)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "read report: " + e.Error()}, false
	}
	if !utf8.Valid(raw) {
		return nil, core.Error{Kind: core.Internal, Detail: "read report: stream did not contain valid UTF-8"}, false
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Length", itoa(len(raw)))
	w.WriteHeader(200)
	_, _ = w.Write(raw)
	return nil, nil, true
}
