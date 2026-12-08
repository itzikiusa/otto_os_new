package swarmhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"

	"otto/internal/channelshttp"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/sessionmodel"
	swruntime "otto/internal/swarm/runtime"
	"otto/internal/swarmrepo"
)

var publicRoutes = []route{
	{"POST", "/api/v1/ingest/swarm/board", "ingest-board"}, {"POST", "/api/v1/ingest/swarm/product", "ingest-product"}, {"POST", "/api/v1/ingest/swarm/mockup", "ingest-mockup"}, {"POST", "/api/v1/ingest/swarm/discovery-report", "ingest-report"},
	{"POST", "/api/v1/webhooks/swarm/{workspace_id}/{swarm_id}", "webhook"},
}

func publicMatch(path string) bool {
	for _, rt := range publicRoutes {
		if _, ok := match(rt.template, path); ok {
			return true
		}
	}
	return false
}
func (h *Handler) servePublic(w http.ResponseWriter, r *http.Request) bool {
	for _, rt := range publicRoutes {
		p, ok := match(rt.template, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.template)
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return true
		}
		for _, seg := range strings.Split(rt.template, "/") {
			if strings.HasPrefix(seg, "{") {
				key := strings.Trim(seg, "{}")
				value, e := url.PathUnescape(p[key])
				if e != nil || !utf8.ValidString(value) {
					httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
					return true
				}
				p[key] = value
			}
		}
		if rt.operation == "webhook" {
			h.webhook(w, r, p)
		} else {
			h.ingest(w, r, rt.operation)
		}
		return true
	}
	return false
}

var boardSchema = serdejson.Schema{Name: "BoardIngestReq", Fields: []serdejson.Field{optionalField("kind", serdejson.String), optionalField("to_agent_id", serdejson.String), {Name: "body", Kind: serdejson.String, Required: true}}}
var productSchema = serdejson.Schema{Name: "ProductIngestReq", Fields: []serdejson.Field{optionalField("title", serdejson.String), {Name: "body_md", Kind: serdejson.String, Required: true}, optionalField("tree_kind", serdejson.String), optionalField("folder", serdejson.String)}}
var mockupSchema = serdejson.Schema{Name: "MockupIngestReq", Fields: []serdejson.Field{{Name: "title", Kind: serdejson.String, Required: true}, optionalField("format", serdejson.String), {Name: "content", Kind: serdejson.String, Required: true}, optionalField("folder", serdejson.String)}}
var reportSchema = serdejson.Schema{Name: "DiscoveryReportIngestReq", Fields: []serdejson.Field{{Name: "report_md", Kind: serdejson.String, Required: true}}}

type ingestRequest struct {
	Kind      *string `json:"kind"`
	ToAgentID *string `json:"to_agent_id"`
	Body      string  `json:"body"`
	Title     *string `json:"title"`
	BodyMD    string  `json:"body_md"`
	TreeKind  *string `json:"tree_kind"`
	Folder    *string `json:"folder"`
	Format    *string `json:"format"`
	Content   string  `json:"content"`
	ReportMD  string  `json:"report_md"`
}
type swarmScope struct {
	swarm                     string
	agent, project, task, run *string
}

func nonemptyField(raw json.RawMessage, key string) *string {
	v := stringField(raw, key)
	if v == nil || *v == "" {
		return nil
	}
	return v
}
func asciiHeader(h http.Header, key string) (string, bool) {
	values, ok := h[http.CanonicalHeaderKey(key)]
	if !ok || len(values) == 0 {
		return "", false
	}
	v := values[0]
	for i := range len(v) {
		if v[i] != '\t' && (v[i] < 32 || v[i] >= 127) {
			return "", false
		}
	}
	return v, true
}
func (h *Handler) verifiedScope(ctx context.Context, s sessionmodel.Session) *swarmScope {
	repo := h.bindings.Repository
	project := nonemptyField(s.Meta, "project_id")
	sid := nonemptyField(s.Meta, "swarm_id")
	if sid == nil {
		if project == nil {
			return nil
		}
		p, e := repo.GetProject(ctx, *project)
		if e != nil {
			return nil
		}
		sid = &p.SwarmID
	}
	row, e := repo.GetSwarm(ctx, *sid)
	if e != nil {
		return nil
	}
	deny := func(what string) *swarmScope {
		slog.Warn("swarm ingest: session meta names an id outside its workspace/swarm; dropped", "session", s.ID, "kind", what)
		return nil
	}
	if row.WorkspaceID != s.WorkspaceID {
		return deny("swarm")
	}
	if project != nil {
		p, e := repo.GetProject(ctx, *project)
		if e != nil || p.SwarmID != row.ID || p.WorkspaceID != s.WorkspaceID {
			return deny("project")
		}
	}
	scope := &swarmScope{swarm: row.ID, project: project, agent: nonemptyField(s.Meta, "agent_id"), task: nonemptyField(s.Meta, "task_id"), run: nonemptyField(s.Meta, "run_id")}
	if scope.agent != nil {
		v, e := repo.GetAgent(ctx, *scope.agent)
		if e != nil || v.SwarmID != row.ID {
			return deny("agent")
		}
	}
	if scope.task != nil {
		v, e := repo.GetTask(ctx, *scope.task)
		if e != nil || v.SwarmID != row.ID {
			return deny("task")
		}
	}
	if scope.run != nil {
		v, e := repo.GetRun(ctx, *scope.run)
		if e != nil || v.SwarmID != row.ID {
			return deny("run")
		}
	}
	return scope
}
func (h *Handler) ingest(w http.ResponseWriter, r *http.Request, op string) {
	schema := boardSchema
	switch op {
	case "ingest-product":
		schema = productSchema
	case "ingest-mockup":
		schema = mockupSchema
	case "ingest-report":
		schema = reportSchema
	}
	req, e := decode[ingestRequest](w, r, schema)
	if e != nil {
		return
	}
	finish := func() { w.WriteHeader(204) }
	sid, ok := asciiHeader(r.Header, "X-Otto-Session")
	if !ok {
		finish()
		return
	}
	token, _ := asciiHeader(r.Header, "X-Otto-Token")
	if !h.bindings.Manager.VerifyIngestToken(sid, token) {
		finish()
		return
	}
	session, e := h.bindings.Manager.Get(r.Context(), sid)
	if e != nil {
		finish()
		return
	}
	if (op == "ingest-board" || op == "ingest-product") && nonemptyField(session.Meta, "swarm_id") == nil {
		finish()
		return
	}
	scope := h.verifiedScope(r.Context(), session)
	if scope == nil {
		finish()
		return
	}
	switch op {
	case "ingest-board":
		body := strings.TrimSpace(req.Body)
		if scope.agent == nil || body == "" {
			finish()
			return
		}
		raw, _ := json.Marshal(map[string]string{"session_id": sid})
		v, e := h.bindings.Repository.CreateMessage(r.Context(), swarmrepo.NewMessage{SwarmID: scope.swarm, WorkspaceID: session.WorkspaceID, ProjectID: scope.project, TaskID: scope.task, RunID: scope.run, AuthorAgentID: scope.agent, ToAgentID: req.ToAgentID, Kind: otherwise(req.Kind, "message"), Body: body, Meta: raw})
		if e == nil {
			h.emitBoard(v)
		} else {
			slog.Warn("swarm board ingest", "error", e)
		}
	case "ingest-product":
		if h.productIngest(r.Context(), session, *scope, req) == 400 {
			w.WriteHeader(400)
			return
		}
	case "ingest-mockup":
		if h.mockupIngest(r.Context(), session, *scope, req) == 400 {
			w.WriteHeader(400)
			return
		}
	case "ingest-report":
		if scope.project != nil {
			if run, e := h.bindings.Products.GetDiscoveryRunByProject(r.Context(), *scope.project); e == nil && run != nil {
				if body := strings.TrimSpace(req.ReportMD); body != "" {
					if e = h.bindings.Products.SetDiscoveryRunReport(r.Context(), run.ID, body); e != nil {
						slog.Warn("swarm discovery report ingest", "error", e)
					}
				}
			}
		}
	}
	finish()
}

var webhookGoalSchema = func() serdejson.Schema {
	s := createGoalSchema
	s.Name = "WebhookGoalReq"
	s.Fields = append([]serdejson.Field{}, s.Fields[:len(s.Fields)-1]...)
	return s
}()
var webhookSchema = serdejson.Schema{Name: "SwarmTriggerReq", Fields: []serdejson.Field{{Name: "goal", Kind: serdejson.String, Required: true}, optionalField("name", serdejson.String), optionalField("repo_path", serdejson.String), {Name: "goals", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &webhookGoalSchema}}, optionalField("callback_url", serdejson.String), optionalField("start", serdejson.Bool)}}

func (h *Handler) webhook(w http.ResponseWriter, r *http.Request, p map[string]string) {
	fields, ok := httpjson.Decode(w, r, webhookSchema)
	if !ok {
		return
	}
	if _, failure := channelshttp.WebhookKeyGuard(r.Context(), h.bindings.Store, h.bindings.Secrets, p["workspace_id"], r.Header); failure != nil {
		failure.Write(w, r)
		return
	}
	row, e := h.bindings.Repository.GetSwarm(r.Context(), p["swarm_id"])
	if e != nil || row.WorkspaceID != p["workspace_id"] {
		w.WriteHeader(404)
		return
	}
	goal := otherwise(httpjson.StringField(fields, "goal"), "")
	if strings.TrimSpace(goal) == "" {
		httpjson.Text(w, 400, "goal is required")
		return
	}
	var rawGoals []json.RawMessage
	_ = json.Unmarshal(fields["goals"], &rawGoals)
	goals := []swruntime.GoalSpec{}
	for i, raw := range rawGoals {
		values, failure := serdejson.Parse(raw, webhookGoalSchema)
		if failure != nil {
			problem(w, failure)
			return
		}
		g, e := plainFields[createGoal](values, webhookGoalSchema)
		if e != nil {
			problem(w, e)
			return
		}
		if norm(g.VerifyCmd) != "" {
			httpjson.Text(w, 400, fmt.Sprintf("goals[%d].verify_cmd is not accepted over the webhook; configure verification commands on the swarm's goals in Otto", i))
			return
		}
		goals = append(goals, swruntime.GoalSpec{Title: g.Title, Description: g.Description, Metric: g.Metric, Comparator: g.Comparator, TargetValue: g.TargetValue, BlockValue: g.BlockValue, MaxRetries: g.MaxRetries, Blocking: g.Blocking})
	}
	var path *string
	if wanted := norm(httpjson.StringField(fields, "repo_path")); wanted != "" {
		repos, e := h.options.RepoReader.ListWorkspaceRepos(r.Context(), row.WorkspaceID)
		if e != nil {
			if errors.Is(e, ErrGitCapabilityUnavailable) {
				httpjson.Text(w, 400, e.Error())
				return
			}
			slog.Warn("swarm webhook: list repos", "error", e)
			w.WriteHeader(500)
			return
		}
		expanded := wanted
		if wanted == "~" {
			expanded = h.bindings.Home
		} else if strings.HasPrefix(wanted, "~/") {
			expanded = strings.TrimRight(h.bindings.Home, "/") + "/" + wanted[2:]
		}
		normalized := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }
		for _, repo := range repos {
			if normalized(repo.Path) == normalized(expanded) || repo.Name == wanted || repo.ID == wanted {
				path = pointer(repo.Path)
				break
			}
		}
		if path == nil {
			httpjson.Text(w, 400, "repo_path is not a repository registered in this workspace")
			return
		}
	}
	var origin *swruntime.Origin
	if callback := httpjson.StringField(fields, "callback_url"); norm(callback) != "" {
		origin = &swruntime.Origin{Channel: "webhook", Chat: *callback}
	}
	start := otherwise(httpjson.BoolField(fields, "start"), true)
	id, e := h.options.Runtime.Launch(r.Context(), row, swruntime.LaunchOpts{Goal: goal, Name: httpjson.StringField(fields, "name"), RepoPath: path, Goals: goals, Origin: origin, Start: start, CreatedBy: row.CreatedBy})
	if e != nil {
		slog.Warn("swarm webhook: launch", "error", e)
		w.WriteHeader(500)
		return
	}
	respond(w, 202, map[string]any{"swarm_id": row.ID, "project_id": id, "started": start})
}
