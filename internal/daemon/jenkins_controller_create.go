package daemon

import (
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"otto/internal/audit"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
)

var jenkinsCreateControllerSchema = httpjson.Schema{
	Name: "CreateControllerReq",
	Fields: []httpjson.Field{
		{Name: "name", Kind: httpjson.String, Required: true},
		{Name: "url", Kind: httpjson.String, Required: true},
		{Name: "username", Kind: httpjson.String, Required: true},
		{Name: "token", Kind: httpjson.String, Required: true},
		{Name: "workspace_id", Kind: httpjson.String, Nullable: true, Default: true},
		{Name: "environment", Kind: httpjson.Enum, Nullable: true, Default: true, Variants: []string{"dev", "staging", "prod"}},
		{Name: "color", Kind: httpjson.String, Nullable: true, Default: true},
		{Name: "allow_private", Kind: httpjson.Bool, Nullable: true, Default: true},
	},
}

func (h *jenkinsReadHost) createController(c *gin.Context, actor string) {
	ctx := c.Request.Context()
	fields, ok := httpjson.Decode(c.Writer, c.Request, jenkinsCreateControllerSchema)
	if !ok {
		return
	}
	name := strings.TrimSpace(*httpjson.StringField(fields, "name"))
	username := strings.TrimSpace(*httpjson.StringField(fields, "username"))
	token := strings.TrimSpace(*httpjson.StringField(fields, "token"))
	for _, check := range []struct{ field, value string }{{"name", name}, {"username", username}, {"API token", token}} {
		if check.value == "" {
			WriteProblem(c.Writer, core.Error{Kind: core.Invalid, Detail: check.field + " is required"})
			return
		}
	}
	item := jenkinsSavedController{
		Name: name, Username: username, URL: *httpjson.StringField(fields, "url"),
		Environment: "dev", CreatedBy: &actor,
		WorkspaceID: cleanJenkinsControllerField(httpjson.StringField(fields, "workspace_id")),
		Color:       cleanJenkinsControllerField(httpjson.StringField(fields, "color")),
	}
	if value := httpjson.StringField(fields, "environment"); value != nil {
		item.Environment = *value
	}
	if value := httpjson.BoolField(fields, "allow_private"); value != nil {
		item.AllowPrivate = *value
	}
	target, err := h.jenkinsReadTarget(item)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	item.URL = target.base.String()

	if err := ctx.Err(); err != nil {
		return
	}
	item.ID = core.NewID()
	ref := "jenkins-" + item.ID
	if h.secrets == nil || h.secrets.Put(ref, token) != nil {
		WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: "store Jenkins API token"})
		return
	}
	now := chronotime.Now()
	item.CreatedAt, item.UpdatedAt, item.HasToken = now, now, true
	err = h.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO jenkins_controllers
			(id, workspace_id, name, url, username, secret_ref, environment, color, allow_private, created_by, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, item.ID, item.WorkspaceID, item.Name, item.URL, item.Username,
			ref, item.Environment, item.Color, item.AllowPrivate, actor, now.RFC3339(), now.RFC3339())
		return err
	})
	if err != nil {
		if err := h.secrets.Delete(ref); err != nil {
			slog.Warn("Jenkins controller credential cleanup failed")
		}
		WriteProblem(c.Writer, core.Error{Kind: core.Internal, Detail: "insert Jenkins controller"})
		return
	}

	raw, _ := json.Marshal(map[string]string{
		"name": item.Name, "url": item.URL, "username": item.Username, "environment": item.Environment,
	})
	detail := json.RawMessage(raw)
	if _, err := audit.New(h.store).Insert(ctx, audit.NewAuditEntry{
		UserID: &actor, Action: "jenkins.controller_create", Target: &item.ID, Detail: &detail,
	}); err != nil {
		slog.Warn("Jenkins controller creation audit failed")
	}
	writeJSON(c.Writer, c.Request, http.StatusCreated, item)
}

func cleanJenkinsControllerField(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
