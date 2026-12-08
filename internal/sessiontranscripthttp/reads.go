package sessiontranscripthttp

import (
	"context"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"otto/internal/transcript/hostfold"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func (h *handler) sessionGate(ctx context.Context, a auth.Context, id string, min auth.Role) (sessionmodel.Session, error) {
	s, e := h.o.Manager.Get(ctx, id)
	if e != nil {
		return s, e
	}
	if e = h.o.Policy.Workspace(ctx, a, s.WorkspaceID, min); e != nil {
		return s, e
	}
	return s, h.o.Policy.Session(ctx, a, s)
}
func parseTouch(w http.ResponseWriter, r *http.Request) (bool, bool) {
	view, seen := false, false
	for _, item := range strings.Split(r.URL.RawQuery, "&") {
		k, v, _ := strings.Cut(item, "=")
		if formDecode(k) != "view" {
			continue
		}
		if seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `view`")
			return false, false
		}
		seen = true
		switch formDecode(v) {
		case "true":
			view = true
		case "false":
		default:
			httpjson.Text(w, 400, "Failed to deserialize query string: view: provided string was not `true` or `false`")
			return false, false
		}
	}
	return view, true
}
func debugReason(r transcript.UnavailableReason) string {
	switch r {
	case transcript.NoProviderSessionID:
		return "NoProviderSessionId"
	case transcript.TranscriptMissing:
		return "TranscriptMissing"
	case transcript.ProviderUnsupported:
		return "ProviderUnsupported"
	case transcript.CodexRolloutUnresolved:
		return "CodexRolloutUnresolved"
	}
	return string(r)
}
func (h *handler) touch(w http.ResponseWriter, r *http.Request, a auth.Context, id string, view bool) {
	s, e := h.sessionGate(r.Context(), a, id, auth.Viewer)
	if e != nil {
		problem(w, r, e)
		return
	}
	h.o.Manager.NoteView(id)
	// Native history is projected by the owned transport, never a file tailer.
	// Maintenance must not activate its provider or attach a retained thread.
	if metadata(s)["agent_transport"] == "codex_app_server" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !view && !h.o.Manager.IsLive(id) && s.Status == sessionmodel.Reconnectable && s.ProviderSessionID != nil {
		_ = h.o.Manager.EnsureLive(r.Context(), id)
	}
	if !h.o.Manager.IsLive(id) {
		w.WriteHeader(204)
		return
	}
	resolved, why := h.resolve(r.Context(), s)
	if why != nil {
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "transcript unavailable: " + debugReason(*why)})
		return
	}
	h.o.Live.Touch(s, resolved.provider, resolved.path)
	w.WriteHeader(204)
}
func (h *handler) touchWorkspace(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	if e := h.o.Policy.Workspace(r.Context(), a, id, auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	rows, e := h.o.Manager.LiveAgentSessions(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	armed := 0
	for _, s := range rows {
		if s.Kind != sessionmodel.Agent || !h.o.Manager.IsLive(s.ID) {
			continue
		}
		if h.o.Policy.Session(r.Context(), a, s) != nil {
			continue
		}
		p := effectiveProvider(s)
		if p != "claude" && p != "codex" {
			continue
		}
		resolved, why := h.resolve(r.Context(), s)
		if why != nil {
			continue
		}
		h.o.Live.Touch(s, resolved.provider, resolved.path)
		armed++
	}
	write(w, r, 200, map[string]int{"armed": armed})
}
func (h *handler) image(w http.ResponseWriter, r *http.Request, a auth.Context, id, img string) {
	s, e := h.sessionGate(r.Context(), a, id, auth.Viewer)
	if e != nil {
		problem(w, r, e)
		return
	}
	resolved, why := h.resolve(r.Context(), s)
	if why != nil {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "transcript not available"})
		return
	}
	path, mime, ok := hostfold.ImageStore(h.o.DataDir, resolved.provider, resolved.path).Find(img)
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "image not found"})
		return
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "read image: " + e.Error()})
		return
	}
	serveBytes(w, r, raw, mime, filepath.Base(path), true)
}
func serveBytes(w http.ResponseWriter, r *http.Request, raw []byte, mime, name string, inline bool) {
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	name = strings.Map(func(c rune) rune {
		if strings.ContainsRune("\"\\\n\r", c) {
			return -1
		}
		return c
	}, name)
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", disposition+"; filename=\""+name+"\"")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		w.Write(raw)
	}
}
func (h *handler) tool(w http.ResponseWriter, r *http.Request, a auth.Context, id, tool string) {
	s, e := h.sessionGate(r.Context(), a, id, auth.Viewer)
	if e != nil {
		problem(w, r, e)
		return
	}
	resolved, why := h.resolve(r.Context(), s)
	if why != nil {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "transcript not available"})
		return
	}
	block, live := h.o.Live.Tool(id, resolved.provider, resolved.path, tool)
	if !live {
		snap, e := h.fold(r.Context(), resolved, nil)
		if e != nil {
			problem(w, r, e)
			return
		}
		for i := len(snap.Folded.Turns) - 1; i >= 0 && block == nil; i-- {
			for _, b := range snap.Folded.Turns[i].Turn.Blocks {
				if b.Kind == "tool_call" && b.ID == tool {
					copy := b
					block = &copy
					break
				}
			}
		}
	}
	if block == nil {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "tool call not found"})
		return
	}
	write(w, r, 200, block)
}
func (h *handler) sessionArtifacts(ctx context.Context, s sessionmodel.Session) ([]transcript.Artifact, error) {
	resolved, why := h.resolve(ctx, s)
	if why != nil {
		return []transcript.Artifact{}, nil
	}
	arts, ok := h.o.Live.Artifacts(ctx, s.ID, resolved.provider, resolved.path)
	if !ok {
		snap, e := h.fold(ctx, resolved, nil)
		if e != nil {
			return nil, e
		}
		arts = snap.Folded.Artifacts
	}
	return newestFirst(arts), nil
}
func (h *handler) artifacts(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	s, e := h.sessionGate(r.Context(), a, id, auth.Viewer)
	if e != nil {
		problem(w, r, e)
		return
	}
	arts, e := h.sessionArtifacts(r.Context(), s)
	if e != nil {
		problem(w, r, e)
		return
	}
	h.o.Mirror.ScheduleAll(s, arts)
	write(w, r, 200, arts)
}

func newestFirst(arts []transcript.Artifact) []transcript.Artifact {
	out := append([]transcript.Artifact{}, arts...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].ProducedAt, out[j].ProducedAt
		if a == nil {
			return false
		}
		if b == nil {
			return true
		}
		return *a > *b
	})
	return out
}

func (h *handler) artifact(w http.ResponseWriter, r *http.Request, a auth.Context, id, artifactID string) {
	session, e := h.sessionGate(r.Context(), a, id, auth.Viewer)
	if e != nil {
		problem(w, r, e)
		return
	}
	arts, e := h.sessionArtifacts(r.Context(), session)
	if e != nil {
		problem(w, r, e)
		return
	}
	var found *transcript.Artifact
	for _, a := range arts {
		if a.ID == artifactID {
			copy := a
			found = &copy
			break
		}
	}
	if found == nil {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "artifact not found"})
		return
	}
	if found.Path == nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "artifact has no local file (a link)"})
		return
	}
	canonical, e := confineArtifact(*found.Path, session.CWD, h.o.DataDir, h.o.TempDir, h.o.Home, a.EffectiveUser.IsRoot && human(a))
	if e != nil {
		problem(w, r, e)
		return
	}
	raw, e := readArtifactCapped(canonical, ArtifactCap)
	if e != nil {
		problem(w, r, e)
		return
	}
	mime := found.MIME
	if mime == nil {
		mime = transcript.MIMEForPath(*found.Path)
	}
	kind := "application/octet-stream"
	if mime != nil {
		kind = *mime
	}
	serveBytes(w, r, raw, kind, found.Label, strings.HasPrefix(kind, "image/") && kind != "image/svg+xml")
}
