package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/gin-gonic/gin"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
)

const jenkinsControllersRoute = "/api/v1/jenkins/controllers"

type jenkinsSavedController struct {
	ID           string          `json:"id"`
	WorkspaceID  *string         `json:"workspace_id,omitempty"`
	Name         string          `json:"name"`
	URL          string          `json:"url"`
	Username     string          `json:"username"`
	HasToken     bool            `json:"has_token"`
	Environment  string          `json:"environment"`
	Color        *string         `json:"color,omitempty"`
	AllowPrivate bool            `json:"allow_private"`
	CreatedBy    *string         `json:"created_by,omitempty"`
	CreatedAt    chronotime.Time `json:"created_at"`
	UpdatedAt    chronotime.Time `json:"updated_at"`
	secretRef    *string
}

const jenkinsSavedControllerColumns = "id, workspace_id, name, url, username, secret_ref, environment, color, allow_private, created_by, created_at, updated_at"

func scanJenkinsSavedController(row interface{ Scan(...any) error }) (jenkinsSavedController, error) {
	var c jenkinsSavedController
	var created, updated string
	var allowPrivate int64
	if err := row.Scan(&c.ID, &c.WorkspaceID, &c.Name, &c.URL, &c.Username, &c.secretRef, &c.Environment,
		&c.Color, &allowPrivate, &c.CreatedBy, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c, core.Error{Kind: core.NotFound, Detail: "Jenkins controller"}
		}
		return c, core.Error{Kind: core.Internal, Detail: "read saved Jenkins controller"}
	}
	var err error
	if c.CreatedAt, err = chronotime.ParseRFC3339(created); err == nil {
		c.UpdatedAt, err = chronotime.ParseRFC3339(updated)
	}
	if err != nil {
		return c, core.Error{Kind: core.Internal, Detail: "invalid saved Jenkins timestamp"}
	}
	c.HasToken, c.AllowPrivate = c.secretRef != nil, allowPrivate != 0
	switch c.Environment {
	case "dev", "staging", "prod":
	default:
		c.Environment = "dev"
	}
	return c, nil
}

type jenkinsReadHost struct {
	ctx         context.Context
	store       *state.Store
	secrets     secrets.SecretStore
	packages    *spa.FirstPartyPluginUI
	strict      *http.Client
	loopback    *http.Client
	primary     uint16
	configured  uint16
	livePort    func() (uint16, bool)
	tempDir     string
	jobReads    chan struct{}
	statusReads chan struct{}
	builds      jenkinsBuildState
}

func mountJenkinsSavedReads(ctx context.Context, router *gin.Engine, store *state.Store, tokens *auth.Repo,
	grants *access.GrantsRepo, options BootOptions, packages *spa.FirstPartyPluginUI, tempDir string,
) func() {
	h := &jenkinsReadHost{ctx: ctx, store: store, secrets: options.Secrets, packages: packages, tempDir: tempDir,
		jobReads: make(chan struct{}, 4), statusReads: make(chan struct{}, 4)}
	if primary, err := url.Parse(options.apiOrigin); err == nil {
		port, _ := strconv.ParseUint(primary.Port(), 10, 16)
		h.primary = uint16(port)
	}
	if raw, ok := lookupEnvFrom(options.Environment)("OTTO_PORT"); ok {
		port, _ := strconv.ParseUint(raw, 10, 16)
		h.configured = uint16(port)
	}
	if options.shareTransport != nil {
		h.livePort = options.shareTransport.LivePort
	}
	h.strict, h.loopback = jenkinsReadClients(h)
	resolve := awsFullAuthContext(tokens)
	authorized := func(need access.Capability, handle func(*gin.Context, auth.Context)) gin.HandlerFunc {
		return func(c *gin.Context) {
			r := c.Request
			user, err := resolve(r)
			if err == nil {
				err = authorizeJenkins(r, user, grants, need)
			}
			if err != nil {
				WriteProblem(c.Writer, err)
				return
			}
			handle(c, user)
		}
	}
	mount := func(path string, head access.Capability, read func(*gin.Context)) {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			router.Handle(method, path, authorized(head, func(c *gin.Context, _ auth.Context) { read(c) }))
		}
	}
	router.POST(jenkinsControllersRoute, authorized(access.Admin, func(c *gin.Context, user auth.Context) {
		h.createController(c, user.EffectiveUser.ID)
	}))
	router.POST(jenkinsControllersRoute+"/:id/test", authorized(access.View, func(c *gin.Context, _ auth.Context) {
		h.testController(c)
	}))
	mount(jenkinsControllersRoute, access.Admin, h.listControllers)
	mount(jenkinsControllersRoute+"/:id", access.Admin, h.getController)
	mount(jenkinsControllersRoute+"/:id/jobs", access.Edit, h.jobs)
	mount(jenkinsControllersRoute+"/:id/status", access.Edit, h.status)
	mount(jenkinsControllersRoute+"/:id/queue/:item", access.Edit, h.queueItem)
	mount(jenkinsControllersRoute+"/:id/job", access.Edit, h.job)
	mount(jenkinsControllersRoute+"/:id/build", access.Edit, h.build)
	mount(jenkinsConsoleLogRoute, access.Edit, h.consoleLog)
	mount(jenkinsStageLogRoute, access.Edit, h.stageLog)
	return func() {
		h.strict.CloseIdleConnections()
		h.loopback.CloseIdleConnections()
	}
}

func authorizeJenkins(r *http.Request, user auth.Context, grants *access.GrantsRepo, write access.Capability) error {
	switch {
	case user.MCPOnly:
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	case user.Scope != nil && user.Scope.OTPPending:
		return forbidden("share requires email-OTP verification")
	case user.Scope != nil:
		return forbidden("share token is scoped to a single session")
	}
	need := access.View
	if r.Method != http.MethodGet {
		// The source uses the route capability for HEAD and write verbs.
		need = write
	}
	return grants.CheckGlobal(r.Context(), user.EffectiveUser, access.Ci, need, "requires ci:"+need.String())
}

func (h *jenkinsReadHost) listControllers(c *gin.Context) {
	rows, err := h.store.Reader.QueryContext(c.Request.Context(), "SELECT "+jenkinsSavedControllerColumns+
		" FROM jenkins_controllers ORDER BY name COLLATE NOCASE")
	if err != nil {
		WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: "list saved Jenkins controllers"})
		return
	}
	defer rows.Close()
	items := make([]jenkinsSavedController, 0)
	for rows.Next() {
		item, err := scanJenkinsSavedController(rows)
		if err != nil {
			WriteProblem(c.Writer, err)
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: "list saved Jenkins controllers"})
		return
	}
	writeJSON(c.Writer, c.Request, http.StatusOK, items)
}

func (h *jenkinsReadHost) controller(ctx context.Context, id string) (jenkinsSavedController, error) {
	return scanJenkinsSavedController(h.store.Reader.QueryRowContext(ctx,
		"SELECT "+jenkinsSavedControllerColumns+" FROM jenkins_controllers WHERE id=?", id))
}

func (h *jenkinsReadHost) getController(c *gin.Context) {
	item, err := h.controller(c.Request.Context(), c.Param("id"))
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	writeJSON(c.Writer, c.Request, http.StatusOK, item)
}

type jenkinsJobPage struct {
	Jobs       json.RawMessage `json:"jobs"`
	HasMore    bool            `json:"has_more,omitempty"`
	NextOffset *uint64         `json:"next_offset,omitempty"`
}

func (h *jenkinsReadHost) jobs(c *gin.Context) {
	query, err := parseJenkinsTreeQuery(c.Request.URL.RawQuery)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	select {
	case h.jobReads <- struct{}{}:
		defer func() { <-h.jobReads }()
	case <-ctx.Done():
		return
	default:
		WriteProblem(c.Writer, core.Error{Kind: core.Upstream, Detail: "Jenkins job tree is busy. Retry shortly."})
		return
	}
	item, err := h.controller(ctx, c.Param("id"))
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	page, err := h.readJobPage(ctx, item, query)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	if query.paged {
		writeJSON(c.Writer, c.Request, http.StatusOK, page)
		return
	}
	if page.NextOffset != nil {
		c.Header("X-Jenkins-Next-Offset", strconv.FormatUint(*page.NextOffset, 10))
	}
	writeJSON(c.Writer, c.Request, http.StatusOK, page.Jobs)
}
