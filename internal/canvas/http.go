package canvas

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

const SceneBodyLimit = 25 * 1024 * 1024

type HTTPOptions struct {
	Repo    *Repo
	Manager *sessionmanager.Manager
	Events  *events.Bus
	Resolve func(*http.Request) (auth.Context, error)
	Policy  HTTPPolicy
	Assist  *Assist
}
type canvasHTTP struct{ o HTTPOptions }

// NewHTTP borrows all services. Its host owns request admission/cancellation and
// must join HTTP work before shutting down the manager, bus or shared store.
func NewHTTP(o HTTPOptions) (http.Handler, error) {
	if o.Repo == nil || o.Manager == nil || o.Events == nil || o.Resolve == nil || nilCanvasPolicy(o.Policy) {
		return nil, errors.New("Canvas HTTP requires actual repository, manager, events, authentication and request/workspace policy")
	}
	if o.Assist != nil && o.Assist.ctx == nil {
		return nil, errors.New("Canvas HTTP requires a constructed actual assist service")
	}
	return &canvasHTTP{o}, nil
}

func nilCanvasPolicy(p HTTPPolicy) bool {
	if p == nil {
		return true
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}

type canvasRoute struct{ kind, pattern, allow, ws, id, version, sha, session string }

func matchCanvasRoute(path string) canvasRoute {
	p := strings.Split(path, "/")
	if len(p) < 5 || p[0] != "" || p[1] != "api" || p[2] != "v1" {
		return canvasRoute{}
	}
	for _, v := range p[3:] {
		if v == "" {
			return canvasRoute{}
		}
	}
	if p[3] == "workspaces" && len(p) == 7 && p[5] == "canvas" && p[6] == "scenes" {
		return canvasRoute{kind: "collection", pattern: "/api/v1/workspaces/{ws}/canvas/scenes", allow: "GET,HEAD,POST", ws: p[4]}
	}
	if p[3] == "sessions" && len(p) >= 6 && p[5] == "canvas-refs" {
		r := canvasRoute{kind: "refs", pattern: "/api/v1/sessions/{sid}/canvas-refs", allow: "GET,HEAD,POST", session: p[4]}
		if len(p) == 6 {
			return r
		}
		if len(p) == 7 {
			r.kind = "ref"
			r.id = p[6]
			r.pattern += "/{scene_id}"
			r.allow = "DELETE"
			return r
		}
		return canvasRoute{}
	}
	if p[3] != "canvas" {
		return canvasRoute{}
	}
	if len(p) == 6 && p[4] == "assist" && p[5] == "preview" {
		return canvasRoute{kind: "assist-preview", pattern: "/api/v1/canvas/assist/preview", allow: "POST"}
	}
	if p[4] == "files" && len(p) == 6 {
		return canvasRoute{kind: "file", pattern: "/api/v1/canvas/files/{sha}", allow: "GET,HEAD", sha: p[5]}
	}
	if p[4] != "scenes" {
		return canvasRoute{}
	}
	if len(p) == 5 {
		return canvasRoute{kind: "global", pattern: "/api/v1/canvas/scenes", allow: "GET,HEAD"}
	}
	r := canvasRoute{kind: "scene", pattern: "/api/v1/canvas/scenes/{id}", allow: "GET,HEAD,PUT,DELETE", id: p[5]}
	if len(p) == 6 {
		return r
	}
	if p[6] == "assist" {
		if len(p) == 7 {
			r.kind = "assist-scene"
			r.pattern += "/assist"
			r.allow = "POST"
			return r
		}
		if len(p) == 8 && p[7] == "stop" {
			r.kind = "assist-stop"
			r.pattern += "/assist/stop"
			r.allow = "POST"
			return r
		}
	}
	if len(p) == 7 && p[6] == "versions" {
		r.kind = "versions"
		r.pattern += "/versions"
		r.allow = "GET,HEAD"
		return r
	}
	if len(p) == 9 && p[6] == "versions" && p[8] == "restore" {
		r.kind = "restore"
		r.version = p[7]
		r.pattern += "/versions/{vid}/restore"
		r.allow = "POST"
		return r
	}
	return canvasRoute{}
}

type canvasHeadWriter struct{ http.ResponseWriter }

func (w canvasHeadWriter) Write(p []byte) (int, error) { return len(p), nil }
func canvasJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(value); e != nil {
		http.Error(w, "internal: response serialization failed", 500)
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func canvasProblem(w http.ResponseWriter, r *http.Request, err error) {
	status, p := core.AsProblem(err)
	canvasJSON(w, r, status, p)
}
func (h *canvasHTTP) admit(w http.ResponseWriter, r *http.Request, pattern string) (auth.Context, bool) {
	a, e := h.o.Resolve(r)
	if e == nil && a.EffectiveUser.ID == "" {
		e = core.Error{Kind: core.Unauthorized}
	}
	if e == nil && a.MCPOnly {
		e = core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	if e == nil {
		e = h.o.Policy.Authorize(r, a, pattern)
	}
	// The concrete policy orders credentials → scope → feature. Keep the
	// deny-by-default scope boundary even for a custom host policy that succeeds.
	if e == nil {
		e = canvasScopeError(a)
	}
	if e != nil {
		canvasProblem(w, r, e)
		return a, false
	}
	return a, true
}
func (h *canvasHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = canvasHeadWriter{w}
	}
	rt := matchCanvasRoute(r.URL.EscapedPath())
	if rt.kind == "" || strings.HasPrefix(rt.kind, "assist-") && h.o.Assist == nil {
		w.WriteHeader(404)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		if m == r.Method {
			allowed = true
		}
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, rt.pattern)
	if !ok {
		return
	}
	nameID := "id"
	if rt.kind == "ref" {
		nameID = "scene_id"
	}
	for _, field := range []struct {
		name  string
		value *string
	}{{"ws", &rt.ws}, {nameID, &rt.id}, {"vid", &rt.version}, {"sha", &rt.sha}, {"sid", &rt.session}} {
		if *field.value == "" {
			continue
		}
		v, e := url.PathUnescape(*field.value)
		if e != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+field.name+"`")
			return
		}
		*field.value = v
	}
	q, ok := canvasQuery(w, r, rt.kind)
	if !ok {
		return
	}
	// Bytes extraction runs before the scene handler's workspace gate. The
	// custom media/Serde decoder runs afterwards, unlike the refs Json extractor.
	var body []byte
	if rt.kind == "collection" && r.Method == "POST" || rt.kind == "scene" && r.Method == "PUT" {
		var e error
		body, e = io.ReadAll(io.LimitReader(r.Body, SceneBodyLimit+1))
		if e != nil {
			httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
			return
		}
		if len(body) > SceneBodyLimit {
			httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
			return
		}
	}
	var refScene string
	var assistReq AssistReq
	if rt.kind == "refs" && r.Method == "POST" {
		values, yes := httpjson.Decode(w, r, httpjson.Schema{Name: "AddRefReq", Fields: []httpjson.Field{{Name: "scene_id", Kind: httpjson.String, Required: true}}})
		if !yes {
			return
		}
		refScene = *httpjson.StringField(values, "scene_id")
	}
	if rt.kind == "assist-scene" || rt.kind == "assist-preview" {
		values, yes := httpjson.Decode(w, r, httpjson.Schema{Name: "AssistReq", Fields: []httpjson.Field{{Name: "prompt", Kind: httpjson.String, Required: true}, {Name: "mode", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "workspace_id", Kind: httpjson.String, Nullable: true, Default: true}}})
		if !yes {
			return
		}
		assistReq = AssistReq{Prompt: *httpjson.StringField(values, "prompt"), Mode: httpjson.StringField(values, "mode"), WorkspaceID: httpjson.StringField(values, "workspace_id")}
	}
	if err := h.handle(w, r, a, rt, q, body, refScene, assistReq); err != nil {
		canvasProblem(w, r, err)
	}
}
func canvasJSONBody(r *http.Request, body []byte, decode func([]byte) error) error {
	header := r.Header.Get("Content-Type")
	media, _, _ := strings.Cut(header, ";")
	media = strings.TrimSpace(media)
	if !canvasHeaderASCII(header) || !strings.EqualFold(media, "application/json") && !(strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json")) {
		return core.Error{Kind: core.UnsupportedMedia, Detail: "expected application/json"}
	}
	if err := decode(body); err != nil {
		return core.Error{Kind: core.Invalid, Detail: "invalid JSON body: " + err.Error()}
	}
	return nil
}

// Rust HeaderValue::to_str permits visible ASCII and tab only, including in
// ignored media parameters and otherwise unrelated ETag list entries.
func canvasHeaderASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if !(s[i] >= 32 && s[i] < 127 || s[i] == '\t') {
			return false
		}
	}
	return true
}
func (h *canvasHTTP) checkScene(r *http.Request, a auth.Context, id string, role auth.Role) error {
	ws, e := h.o.Repo.WorkspaceOf(r.Context(), id)
	if e != nil {
		return e
	}
	if ws == nil {
		return absent(id)
	}
	return h.o.Policy.Workspace(r.Context(), a, *ws, role)
}
func (h *canvasHTTP) sceneOut(r *http.Request, s Scene, q map[string]string) (Scene, error) {
	if q["files"] == "ref" {
		return s, nil
	}
	return h.o.Repo.RehydrateLive(r.Context(), s)
}
func (h *canvasHTTP) handle(w http.ResponseWriter, r *http.Request, a auth.Context, rt canvasRoute, q map[string]string, body []byte, refScene string, assistReq AssistReq) error {
	ctx := r.Context()
	repo := h.o.Repo
	user := a.EffectiveUser.ID
	output := func(status int, value any) error { canvasJSON(w, r, status, value); return nil }
	sceneOutput := func(status int, s Scene) error {
		s, e := h.sceneOut(r, s, q)
		if e != nil {
			return e
		}
		return output(status, s)
	}
	switch rt.kind {
	case "assist-scene":
		result, e := h.o.Assist.Scene(ctx, a.EffectiveUser, rt.id, assistReq)
		if e != nil {
			return e
		}
		return output(200, result)
	case "assist-preview":
		result, e := h.o.Assist.Preview(ctx, a.EffectiveUser, assistReq)
		if e != nil {
			return e
		}
		return output(200, result)
	case "assist-stop":
		stopping, e := h.o.Assist.Stop(ctx, a.EffectiveUser, rt.id)
		if e != nil {
			return e
		}
		return output(200, struct {
			Stopping bool `json:"stopping"`
		}{stopping})
	case "global":
		rows, e := repo.ListForUser(ctx, user)
		if e != nil {
			return e
		}
		return output(200, rows)
	case "collection":
		role := auth.Viewer
		if r.Method == "POST" {
			role = auth.Editor
		}
		if e := h.o.Policy.Workspace(ctx, a, rt.ws, role); e != nil {
			return e
		}
		if r.Method != "POST" {
			rows, e := repo.ListForWorkspace(ctx, rt.ws)
			if e != nil {
				return e
			}
			return output(200, rows)
		}
		var req CreateSceneReq
		if e := canvasJSONBody(r, body, req.UnmarshalJSON); e != nil {
			return e
		}
		doc := RawDoc(req.Doc)
		if req.Doc == nil {
			raw, e := orderedjson.Marshal(EmptyDoc(req.Title))
			if e != nil {
				return e
			}
			doc = string(raw)
		}
		provider := "claude"
		if req.Provider != nil {
			provider = *req.Provider
		}
		s, e := repo.Create(ctx, NewScene{WorkspaceID: rt.ws, StoryID: req.StoryID, Title: req.Title, DocJSON: doc, Provider: provider, Section: req.Section, CreatedBy: user})
		if e != nil {
			return e
		}
		return sceneOutput(201, s)
	case "scene":
		if r.Method == "GET" || r.Method == "HEAD" {
			s, e := repo.Get(ctx, rt.id)
			if e != nil {
				return e
			}
			if s == nil {
				return absent(rt.id)
			}
			if e = h.o.Policy.Workspace(ctx, a, s.WorkspaceID, auth.Viewer); e != nil {
				return e
			}
			return sceneOutput(200, *s)
		}
		if e := h.checkScene(r, a, rt.id, auth.Editor); e != nil {
			return e
		}
		if r.Method == "DELETE" {
			if e := repo.Delete(ctx, rt.id); e != nil {
				return e
			}
			w.WriteHeader(204)
			return nil
		}
		var req UpdateSceneReq
		if e := canvasJSONBody(r, body, req.UnmarshalJSON); e != nil {
			return e
		}
		var doc *string
		if req.Doc != nil {
			v := RawDoc(req.Doc)
			doc = &v
			throttle := UserSnapshotEverySeconds
			if _, e := repo.Snapshot(ctx, rt.id, "user", &user, &throttle); e != nil {
				slog.Warn("canvas user-save snapshot failed", "scene", rt.id, "error", e)
			}
		}
		patch := SceneUpdate{Title: req.Title, DocJSON: doc, Thumbnail: req.Thumbnail, Provider: req.Provider, Section: req.Section, StoryID: req.StoryID}
		if q["summary"] == "true" {
			s, e := repo.UpdateSummary(ctx, rt.id, patch)
			if e != nil {
				return e
			}
			return output(200, s)
		}
		s, e := repo.Update(ctx, rt.id, patch)
		if e != nil {
			return e
		}
		return sceneOutput(200, s)
	case "versions", "restore":
		role := auth.Viewer
		if rt.kind == "restore" {
			role = auth.Editor
		}
		if e := h.checkScene(r, a, rt.id, role); e != nil {
			return e
		}
		if rt.kind == "versions" {
			rows, e := repo.ListVersions(ctx, rt.id)
			if e != nil {
				return e
			}
			return output(200, rows)
		}
		doc, e := repo.VersionDoc(ctx, rt.id, rt.version)
		if e != nil {
			return e
		}
		if doc == nil {
			return core.Error{Kind: core.NotFound, Detail: "canvas scene version " + rt.version}
		}
		if _, e = repo.Snapshot(ctx, rt.id, "restore", &user, nil); e != nil {
			return e
		}
		s, e := repo.Update(ctx, rt.id, SceneUpdate{DocJSON: doc})
		if e != nil {
			return e
		}
		return sceneOutput(200, s)
	case "file":
		return h.file(w, r, a, rt.sha)
	case "refs", "ref":
		s, e := h.o.Manager.Get(ctx, rt.session)
		if e != nil {
			return e
		}
		role := auth.Viewer
		if r.Method != "GET" && r.Method != "HEAD" {
			role = auth.Editor
		}
		if e = h.o.Policy.Workspace(ctx, a, s.WorkspaceID, role); e != nil {
			return e
		}
		if r.Method == "GET" || r.Method == "HEAD" {
			rows, e := repo.ListRefsForSession(ctx, rt.session)
			if e != nil {
				return e
			}
			return output(200, rows)
		}
		if rt.kind == "ref" {
			e = repo.RemoveRef(ctx, rt.id, rt.session)
		} else {
			scene, err := repo.Get(ctx, refScene)
			if err != nil {
				return err
			}
			if scene == nil {
				return absent(refScene)
			}
			if scene.WorkspaceID != s.WorkspaceID {
				return core.Error{Kind: core.NotFound, Detail: "canvas scene not in this session's workspace"}
			}
			e = repo.AddRef(ctx, refScene, rt.session, s.WorkspaceID, user)
		}
		if e != nil {
			return e
		}
		_, _ = h.o.Events.Publish(events.CanvasRefsChanged{WorkspaceID: s.WorkspaceID, SessionID: rt.session})
		w.WriteHeader(204)
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: "unknown Canvas route"}
}
func (h *canvasHTTP) file(w http.ResponseWriter, r *http.Request, a auth.Context, sha string) error {
	valid := len(sha) == 64
	for i := 0; i < len(sha); i++ {
		b := sha[i]
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
			valid = false
		}
	}
	if !valid {
		return core.Error{Kind: core.Invalid, Detail: "file id must be a sha256 hex digest"}
	}
	missing := core.Error{Kind: core.NotFound, Detail: "canvas file " + sha}
	f, e := h.o.Repo.FileWithWorkspaces(r.Context(), sha)
	if e != nil {
		return e
	}
	if f == nil {
		return missing
	}
	allowed := false
	for _, ws := range f.Workspaces {
		if h.o.Policy.Workspace(r.Context(), a, ws, auth.Viewer) == nil {
			allowed = true
			break
		}
	}
	if !allowed {
		return missing
	}
	etag := `"` + sha + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	conditional := r.Header.Get("If-None-Match")
	if !canvasHeaderASCII(conditional) {
		conditional = ""
	}
	for _, token := range strings.Split(conditional, ",") {
		if strings.TrimSpace(token) == etag {
			w.WriteHeader(304)
			return nil
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(f.DataURL)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = io.WriteString(w, f.DataURL)
	}
	return nil
}
