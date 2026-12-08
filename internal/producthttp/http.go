package producthttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/canvas"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/improve"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	CountMatches  productrepo.TranscriptCounter
	Memory        *product.ProductMemory
	Canvas        *canvas.Repo
	Home, TempDir string
	Swarm         *swarmrepo.Repository
	Store         *state.Store
	Repository    *productrepo.Repository
	Service       *product.Service
	Launcher      *product.Launcher
	Deleter       *product.StoryDeleter
	Media         *product.MediaService
	Blender       *product.BlenderService
	Improvement   *improve.Engine
	MockupAssist  *product.MockupAssist
	Refinement    *product.Refinement
	DiscoveryChat *product.DiscoveryChat
	Resolve       func(*http.Request) (auth.Context, error)
	Guard         func(*http.Request, auth.Context, string) error

	CountBatchMatches productrepo.TranscriptBatchCounter
}
type Handler struct {
	o            Options
	roles        *access.RoleChecker
	activeRoutes []route
}

func New(o Options) (*Handler, error) {
	if (o.Memory != nil && !o.Memory.UsesStore(o.Store)) || (o.Blender != nil && !o.Blender.UsesRepository(o.Repository)) || (o.MockupAssist != nil && (!o.MockupAssist.UsesService(o.Service) || (o.Launcher != nil && !o.MockupAssist.UsesLauncher(o.Launcher)))) || (o.DiscoveryChat != nil && (!o.DiscoveryChat.UsesLauncher(o.Launcher) || !o.DiscoveryChat.UsesCanvas(o.Canvas))) || (o.Canvas != nil && !o.Canvas.UsesStore(o.Store)) || (o.Refinement != nil && !o.Refinement.UsesLauncher(o.Launcher)) || (o.Improvement != nil && (o.Launcher == nil || !o.Launcher.UsesImprovement(o.Improvement))) || (o.Media != nil && !o.Media.UsesRepository(o.Repository)) || (o.Deleter != nil && !o.Deleter.UsesRepository(o.Repository)) || (o.Swarm != nil && !o.Swarm.UsesStore(o.Store)) || o.Store == nil || o.Repository == nil || !o.Repository.UsesStore(o.Store) || !o.Service.UsesRepository(o.Repository) || o.Resolve == nil || o.Guard == nil || (o.Launcher != nil && !o.Launcher.UsesService(o.Service)) {
		return nil, errors.New("Product HTTP requires actual same repository/service/store, authentication and host guard")
	}
	active := append(append([]route(nil), routes...), analysisReadWriteRoutes...)
	if o.Launcher != nil {
		active = append(append([]route(nil), recognizedRoutes...), analysisReadWriteRoutes...)
		active = append(active, analysisAgentRoutes...)
		active = append(active, sessionContextRoutes...)
		if o.Improvement != nil {
			active = append(active, analysisApprovalRoutes...)
		}
	}
	if o.Deleter != nil {
		active = append([]route(nil), active...)
		for i := range active {
			if active[i].name == "story" {
				active[i].allow += ",DELETE"
			}
		}
	}
	if o.Memory != nil {
		active = append(active, memoryIngestRoutes...)
	}
	if o.Blender != nil {
		active = append(append([]route(nil), active...), blenderRoutes...)
	}
	if o.Media != nil {
		active = append(append([]route(nil), active...), mediaRoutes...)
	}
	if o.DiscoveryChat != nil {
		active = append(append([]route(nil), active...), discoveryChatRoutes...)
	}
	if o.Refinement != nil {
		active = append(append([]route(nil), active...), refinementRoutes...)
	}
	if o.MockupAssist != nil {
		active = append(append([]route(nil), active...), mockupAssistRoutes...)
	}
	if o.Canvas != nil {
		active = append(append([]route(nil), active...), linkedCanvasRoutes...)
	}
	return &Handler{o: o, roles: access.NewRoleChecker(o.Store), activeRoutes: active}, nil
}

type route struct{ pattern, name, allow string }

var memoryIngestRoutes = []route{{"/api/v1/workspaces/{ws}/product/stories/{sid}/memory/ingest", "memory-ingest", "POST"}}

// Only physically implemented routes are admitted. Studio routes remain outside
// this table; story DELETE is admitted only with its actual deletion owner.
var routes = []route{
	{"/api/v1/product/versions/{vid}/publish", "publish-version", "POST"},
	{"/api/v1/product/testcase-runs/{rid}/publish", "publish-tests", "POST"},
	{"/api/v1/product/stories/{sid}/questions/post", "post-questions", "POST"},
	{"/api/v1/product/stories/{sid}/refresh", "refresh-story", "POST"},
	{"/api/v1/product/stories/{sid}/children", "create-child", "POST"},
	{"/api/v1/product/testcases/{tid}", "update-testcase", "PATCH"},
	{"/api/v1/product/testcase-runs/{rid}/testcases/bulk-approve", "bulk-approve-testcases", "POST"},
	{"/api/v1/product/testcase-runs/{rid}/testcases/reorder", "reorder-testcases", "POST"},
	{"/api/v1/product/stories/{sid}/swarm", "swarm-link", "GET,HEAD"},
	{"/api/v1/workspaces/{ws}/product/learnings", "learnings", "GET,HEAD,POST"},
	{"/api/v1/product/learnings/{lid}", "learning-item", "PATCH,DELETE"},
	{"/api/v1/product/learnings/{lid}/accept", "accept-learning", "POST"},
	{"/api/v1/product/questions/{qid}", "question-item", "PATCH,DELETE"},
	{"/api/v1/product/notes/{nid}", "note-item", "PATCH,DELETE"},
	{"/api/v1/product/stories/{sid}/publish-as-story", "publish-story", "POST"},
	{"/api/v1/product/stories/{sid}/publish-as-rfc", "publish-rfc", "POST"},
	{"/api/v1/workspaces/{ws}/product/drafts", "create-draft", "POST"},
	{"/api/v1/product/stories/{sid}/draft", "update-draft", "PATCH"},
	{"/api/v1/product/stories/{sid}/versions", "versions", "GET,HEAD"},
	{"/api/v1/product/versions/{vid}", "version", "GET,HEAD"},
	{"/api/v1/product/stories/{sid}/analyses", "analyses", "GET,HEAD"},
	{"/api/v1/product/analyses/{aid}", "analysis", "GET,HEAD"},
	{"/api/v1/product/stories/{sid}/questions", "questions", "GET,HEAD,POST"},
	{"/api/v1/product/stories/{sid}/notes", "notes", "GET,HEAD,POST"},
	{"/api/v1/product/stories/{sid}/events", "events", "GET,HEAD"},
	{"/api/v1/product/stories/{sid}/testcases", "testcases", "GET,HEAD"},
	{"/api/v1/product/stories/{sid}/inject", "inject", "GET,HEAD"},
	{"/api/v1/product/stories/{sid}/transcripts", "transcripts", "GET,HEAD,POST"},
	{"/api/v1/product/stories/{sid}/transcripts/search", "transcript-search", "GET,HEAD"},
	{"/api/v1/product/transcripts/{trid}", "transcript", "GET,HEAD,DELETE"},

	{"/api/v1/workspaces/{ws}/product/stories", "stories", "GET,HEAD,POST"},
	{"/api/v1/product/stories/{sid}", "story", "GET,HEAD,PATCH"},
}

func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	p := map[string]string{}
	for i, s := range want {
		if strings.HasPrefix(s, "{") {
			if got[i] == "" {
				return nil, false
			}
			p[strings.Trim(s, "{}")] = got[i]
		} else if s != got[i] {
			return nil, false
		}
	}
	return p, true
}
func Handles(path string) bool {
	for _, routes := range [][]route{memoryIngestRoutes, blenderRoutes, mockupAssistRoutes, discoveryChatRoutes, sessionContextRoutes, linkedCanvasRoutes, recognizedRoutes, mediaRoutes, analysisReadWriteRoutes, analysisAgentRoutes, analysisApprovalRoutes, refinementRoutes} {
		for _, rt := range routes {
			if _, ok := match(rt.pattern, path); ok {
				return true
			}
		}
	}
	return false
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(value); e != nil {
		http.Error(w, "serialize Product response", 500)
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	var rt route
	var params map[string]string
	for _, candidate := range h.activeRoutes {
		if p, ok := match(candidate.pattern, r.URL.EscapedPath()); ok {
			rt = candidate
			params = p
			break
		}
	}
	if rt.name == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, selectedTemplate(rt.pattern))
	actor, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, actor, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		allowed = allowed || m == r.Method
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	for key, raw := range params {
		v, e := url.PathUnescape(raw)
		if e != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
			return
		}
		params[key] = v
	}
	if rt.name == "memory-ingest" {
		if e = h.roles.Check(r.Context(), actor.EffectiveUser, params["ws"], auth.Editor); e == nil {
			var n int
			n, e = h.o.Memory.IngestStory(r.Context(), h.o.Repository, params["ws"], params["sid"], actor.EffectiveUser.ID)
			if e == nil {
				write(w, r, 200, struct {
					Ingested int `json:"ingested"`
				}{n})
				return
			}
		}
		problem(w, r, e)
		return
	}
	if strings.HasPrefix(rt.name, "discovery-") {
		h.discoveryChat(w, r, actor, rt.name, params)
		return
	}
	if strings.HasPrefix(rt.name, "blender-") {
		h.blender(w, r, actor, rt.name, params)
		return
	}
	if rt.name == "mockup-assist" {
		h.mockupAssist(w, r, actor, params["sid"])
		return
	}
	if strings.HasPrefix(rt.name, "refine-") {
		h.refinement(w, r, actor, rt.name, params)
		return
	}
	if strings.HasPrefix(rt.name, "context-") {
		h.sessionContext(w, r, actor, rt.name, params)
		return
	}
	if rt.name == "linked-canvases" {
		h.linkedCanvases(w, r, actor, params["sid"])
		return
	}
	if strings.HasPrefix(rt.name, "control-") {
		h.analysisControl(w, r, actor, rt.name, params)
		return
	}
	if strings.HasPrefix(rt.name, "media-") {
		h.media(w, r, actor, rt.name, params)
		return
	}
	if strings.HasPrefix(rt.name, "launch-") {
		h.launch(w, r, actor, rt.name, params)
		return
	}
	if rt.name == "publish-story" || rt.name == "publish-rfc" {
		h.publish(w, r, actor, rt.name, params)
		return
	}
	if rt.name == "create-draft" || rt.name == "update-draft" {
		h.draft(w, r, actor, rt.name, params)
		return
	}
	if (rt.name == "questions" || rt.name == "notes") && r.Method == "POST" {
		name := "create-question"
		if rt.name == "notes" {
			name = "create-note"
		}
		h.discussion(w, r, actor, name, params)
		return
	}
	if rt.name == "question-item" || rt.name == "note-item" {
		name := "update-question"
		if rt.name == "note-item" {
			name = "update-note"
		}
		if r.Method == "DELETE" {
			if rt.name == "question-item" {
				name = "delete-question"
			} else {
				name = "delete-note"
			}
		}
		h.discussion(w, r, actor, name, params)
		return
	}
	if rt.name == "learnings" || rt.name == "learning-item" || rt.name == "accept-learning" {
		h.learning(w, r, actor, rt.name, params)
		return
	}
	if rt.name == "swarm-link" {
		h.swarmLink(w, r, actor, params["sid"])
		return
	}
	if rt.name == "update-testcase" || rt.name == "bulk-approve-testcases" || rt.name == "reorder-testcases" {
		h.recordMutation(w, r, actor, rt.name, params)
		return
	}
	if rt.name == "transcripts" && r.Method == "POST" {
		h.recordMutation(w, r, actor, "create-transcript", params)
		return
	}
	if rt.name == "transcript" && r.Method == "DELETE" {
		h.recordMutation(w, r, actor, "delete-transcript", params)
		return
	}
	if rt.name == "story" && r.Method == "DELETE" {
		h.deleteStory(w, r, actor, params["sid"])
		return
	}
	if rt.name == "create-child" || (rt.name == "story" && r.Method == "PATCH") {
		h.storySettings(w, r, actor, rt.name == "create-child", params["sid"])
		return
	}
	if rt.name == "refresh-story" || (rt.name == "stories" && r.Method == "POST") {
		h.sourceAction(w, r, actor, rt.name == "stories", params)
		return
	}
	if rt.name == "post-questions" {
		h.postQuestions(w, r, actor, params["sid"])
		return
	}
	if rt.name == "publish-version" || rt.name == "publish-tests" {
		h.finalPublication(w, r, actor, rt.name == "publish-tests", params)
		return
	}
	query, ok := readQuery(w, r, rt.name)
	if !ok {
		return
	}
	var value any
	switch rt.name {
	case "versions", "version", "analyses", "analysis", "questions", "notes", "events", "testcases", "inject", "transcripts", "transcript-search", "transcript":
		value, e = h.readRelated(r, actor, rt.name, params, query)
	case "stories":
		if e = h.roles.Check(r.Context(), actor.EffectiveUser, params["ws"], auth.Viewer); e == nil {
			if actor.EffectiveUser.IsRoot {
				value, e = h.o.Repository.ListStories(r.Context())
			} else {
				value, e = h.o.Repository.ListStoriesForViewer(r.Context(), actor.EffectiveUser.ID)
			}
		}
	case "story":
		var story productrepo.ProductStory
		story, e = h.o.Repository.GetStory(r.Context(), params["sid"])
		if e == nil {
			e = h.roles.Check(r.Context(), actor.EffectiveUser, story.WorkspaceID, auth.Viewer)
		}
		if e == nil {
			value, e = h.o.Service.StoryDetail(r.Context(), story.ID)
		}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, value)
}
