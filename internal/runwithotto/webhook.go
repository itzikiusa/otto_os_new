package runwithotto

import (
	"context"
	"errors"
	"io"
	"net/http"
	"otto/internal/channels"
	"otto/internal/channelshttp"
	"otto/internal/httpjson"
	"otto/internal/secrets"
	"otto/internal/telemetryrequest"
	"strings"
	"time"
	"unicode/utf8"
)

// RunWebhookOptions binds the concrete shared bridge, never an actor callback.
// A nil Bridge is source onboarding state, not a successful launch substitute.
type RunWebhookOptions struct {
	Runtime *Runtime
	Secrets secrets.SecretStore
	Bridge  *channels.Bridge
}
type RunWebhook struct{ o RunWebhookOptions }

func NewRunWebhook(o RunWebhookOptions) (*RunWebhook, error) {
	if o.Runtime == nil || o.Runtime.o.Service == nil || o.Secrets == nil {
		return nil, errors.New("run webhook requires actual runtime and shared secret store")
	}
	return &RunWebhook{o}, nil
}
func (h *RunWebhook) MatchedTemplate(req *http.Request) string {
	if _, ok := runHTTPMatch("/api/v1/webhooks/{workspace_id}/run", req.URL.EscapedPath()); ok {
		return "/api/v1/webhooks/{workspace_id}/run"
	}
	return ""
}
func (h *RunWebhook) Handles(req *http.Request) bool { return h.MatchedTemplate(req) != "" }
func (h *RunWebhook) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	p, ok := runHTTPMatch("/api/v1/webhooks/{workspace_id}/run", req.URL.EscapedPath())
	if !ok {
		http.NotFound(w, req)
		return
	}
	telemetryrequest.SelectedRoute(req, "/api/v1/webhooks/{workspace_id}/run")
	if req.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	ws := p["workspace_id"]
	if !utf8.ValidString(ws) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `workspace_id`")
		return
	}
	ctx, done, err := h.o.Runtime.admit(req.Context())
	if err != nil {
		runProblem(w, err)
		return
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		c := http.NewResponseController(w)
		_ = c.SetReadDeadline(time.Now())
		_ = c.SetWriteDeadline(time.Now())
		if req.Body != nil {
			_ = req.Body.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		done()
	}()
	// Source Axum Bytes extractor runs before the handler's enabled/key guard;
	// unlike Json, it accepts any media type and caps the buffered body at 2 MiB.
	raw, err := io.ReadAll(io.LimitReader(req.Body, httpjson.DefaultBodyLimit+1))
	if err != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+err.Error())
		return
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return
	}
	if _, problem := channelshttp.WebhookKeyGuard(ctx, h.o.Runtime.o.Service.o.Store, h.o.Secrets, ws, req.Header); problem != nil {
		problem.Write(w, req)
		return
	}
	launch, callback, problem := parseRunWebhook(raw)
	if problem != nil {
		runWebhookProblem(w, 400, "invalid", "invalid JSON body: "+problem.Error())
		return
	}
	if h.o.Bridge == nil {
		runWebhookProblem(w, 503, "unavailable", "no root user yet — finish onboarding first")
		return
	}
	if !h.o.Runtime.webhookRepoInWorkspace(ctx, ws, launch.RepoID) {
		runWebhookProblem(w, 400, "invalid", "repo_id is not a repository registered in this workspace")
		return
	}
	run, err := h.o.Runtime.Launch(ctx, ws, h.o.Bridge.RootUserID(), OriginWebhook, LaunchOrigin{CallbackURL: callback}, launch)
	if err != nil {
		runWebhookProblem(w, 400, "invalid", err.Error())
		return
	}
	runJSON(w, 202, struct {
		Accepted bool   `json:"accepted"`
		RunID    string `json:"run_id"`
		Status   Status `json:"status"`
	}{true, run.ID, run.Status})
}
func runWebhookProblem(w http.ResponseWriter, status int, code, message string) {
	runJSON(w, status, struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{code, message})
}
func (r *Runtime) webhookRepoInWorkspace(ctx context.Context, workspace string, id *string) bool {
	if id == nil || strings.TrimSpace(*id) == "" {
		return true
	}
	repo, err := r.o.Service.gitHost.GetRepo(ctx, strings.TrimSpace(*id))
	return err == nil && repo.WorkspaceID == workspace
}
