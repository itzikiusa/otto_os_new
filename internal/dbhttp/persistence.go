package dbhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/dbviewer"
	"otto/internal/httpjson"
	"otto/internal/identity"
)

func textField(name string, required bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Required: required, Nullable: !required, Default: !required}
}
func optionalValue(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.Value, Nullable: true, Default: true}
}

var newSavedSchema = httpjson.Schema{Name: "NewSavedQueryReq", Fields: []httpjson.Field{textField("connection_id", false), textField("name", true), textField("statement", true)}}
var patchSavedSchema = httpjson.Schema{Name: "UpdateSavedQueryReq", Fields: []httpjson.Field{textField("name", false), textField("statement", false)}}
var newDashboardSchema = httpjson.Schema{Name: "CreateDashboardReq", Fields: []httpjson.Field{textField("name", true)}}
var patchDashboardSchema = httpjson.Schema{Name: "UpdateDashboardReq", Fields: []httpjson.Field{textField("name", false), optionalValue("layout"), {Name: "refresh_secs", Kind: httpjson.Int64, Nullable: true, Default: true}}}
var newWidgetSchema = httpjson.Schema{Name: "CreateWidgetReq", Fields: []httpjson.Field{textField("connection_id", true), textField("title", true), textField("statement", true), {Name: "viz", Kind: httpjson.String, Default: true}, textField("dashboard_id", false), optionalValue("mapping"), optionalValue("options")}}
var patchWidgetSchema = httpjson.Schema{Name: "UpdateWidgetReq", Fields: []httpjson.Field{textField("title", false), textField("statement", false), textField("viz", false), textField("dashboard_id", false), optionalValue("mapping"), optionalValue("options")}}

type savedRequest struct {
	ConnectionID *string `json:"connection_id"`
	Name         string  `json:"name"`
	Statement    string  `json:"statement"`
}
type savedPatch struct {
	Name      *string `json:"name"`
	Statement *string `json:"statement"`
}
type dashboardRequest struct {
	Name string `json:"name"`
}
type dashboardPatch struct {
	Name        *string          `json:"name"`
	Layout      *json.RawMessage `json:"layout"`
	RefreshSecs *int64           `json:"refresh_secs"`
}
type widgetRequest struct {
	ConnectionID string           `json:"connection_id"`
	Title        string           `json:"title"`
	Statement    string           `json:"statement"`
	Viz          string           `json:"viz"`
	DashboardID  *string          `json:"dashboard_id"`
	Mapping      *json.RawMessage `json:"mapping"`
	Options      *json.RawMessage `json:"options"`
}
type widgetPatch struct {
	Title       *string          `json:"title"`
	Statement   *string          `json:"statement"`
	Viz         *string          `json:"viz"`
	DashboardID *string          `json:"dashboard_id"`
	Mapping     *json.RawMessage `json:"mapping"`
	Options     *json.RawMessage `json:"options"`
}

func jsonOrEmpty(raw *json.RawMessage) json.RawMessage {
	if raw == nil {
		return json.RawMessage(`{}`)
	}
	return *raw
}
func (h *handler) persistence(w http.ResponseWriter, r *http.Request, route routeSpec, ids map[string]string, user identity.User) {
	ctx := r.Context()
	db := h.o.DB
	workspace := ids["wid"]
	id := ids["id"]
	switch route.template {
	case "/workspaces/{wid}/db/saved-queries":
		if r.Method == "POST" {
			var request savedRequest
			if !decodeRequest(w, r, newSavedSchema, &request) {
				return
			}
			if e := h.policy.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
				problem(w, r, e)
				return
			}
			result, e := db.CreateSaved(ctx, dbviewer.NewSavedQuery{WorkspaceID: workspace, ConnectionID: request.ConnectionID, Name: request.Name, Statement: request.Statement, CreatedBy: user.ID})
			reply(w, r, result, e)
		} else {
			if e := h.policy.roles.Check(ctx, user, workspace, auth.Viewer); e != nil {
				problem(w, r, e)
				return
			}
			var result []dbviewer.SavedQuery
			var e error
			if user.IsRoot {
				result, e = db.ListSaved(ctx, workspace)
			} else {
				result, e = db.ListSavedForUser(ctx, workspace, user.ID)
			}
			reply(w, r, result, e)
		}
	case "/db/saved-queries/{qid}":
		var request savedPatch
		if r.Method == "PATCH" && !decodeRequest(w, r, patchSavedSchema, &request) {
			return
		}
		saved, e := db.GetSaved(ctx, ids["qid"])
		if e != nil {
			problem(w, r, e)
			return
		}
		if saved.ConnectionID != nil {
			if r.Method == "DELETE" {
				e = h.policy.authorizeDeleteConnection(ctx, user, *saved.ConnectionID)
			} else {
				e = db.Authorize(ctx, *saved.ConnectionID, user.ID, nil, "db_query")
			}
			if e != nil {
				problem(w, r, e)
				return
			}
		}
		if e = h.policy.roles.Check(ctx, user, saved.WorkspaceID, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		if e = h.policy.ownerOrAdmin(ctx, user, saved.CreatedBy, saved.WorkspaceID); e != nil {
			problem(w, r, e)
			return
		}
		if r.Method == "DELETE" {
			if e = db.DeleteSaved(ctx, saved.ID); e != nil {
				problem(w, r, e)
			} else {
				w.WriteHeader(204)
			}
		} else {
			result, e := db.UpdateSaved(ctx, saved.ID, request.Name, request.Statement)
			reply(w, r, result, e)
		}
	case "/workspaces/{wid}/db/dashboards":
		if r.Method == "POST" {
			var request dashboardRequest
			if !decodeRequest(w, r, newDashboardSchema, &request) {
				return
			}
			if e := h.policy.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
				problem(w, r, e)
				return
			}
			result, e := db.CreateDashboard(ctx, workspace, request.Name, user.ID)
			reply(w, r, result, e)
		} else {
			if e := h.policy.roles.Check(ctx, user, workspace, auth.Viewer); e != nil {
				problem(w, r, e)
				return
			}
			var result []dbviewer.Dashboard
			var e error
			if user.IsRoot {
				result, e = db.ListDashboards(ctx, workspace)
			} else {
				result, e = db.ListDashboardsForUser(ctx, workspace, user.ID)
			}
			reply(w, r, result, e)
		}
	case "/db/dashboards/{id}":
		var request dashboardPatch
		if r.Method == "PATCH" && !decodeRequest(w, r, patchDashboardSchema, &request) {
			return
		}
		dash, e := db.GetDashboard(ctx, id)
		if e != nil {
			problem(w, r, e)
			return
		}
		role := auth.Editor
		if r.Method == "GET" || r.Method == "HEAD" {
			role = auth.Viewer
		}
		if e = h.policy.roles.Check(ctx, user, dash.WorkspaceID, role); e != nil {
			problem(w, r, e)
			return
		}
		if e = h.policy.ownerOrAdmin(ctx, user, dash.CreatedBy, dash.WorkspaceID); e != nil {
			problem(w, r, e)
			return
		}
		switch r.Method {
		case "GET", "HEAD":
			reply(w, r, dash, nil)
		case "DELETE":
			if e = db.DeleteDashboard(ctx, id); e != nil {
				problem(w, r, e)
			} else {
				w.WriteHeader(204)
			}
		case "PATCH":
			patch := dbviewer.DashboardPatch{Name: request.Name, Layout: request.Layout}
			if request.RefreshSecs != nil {
				patch.RefreshSecs = &request.RefreshSecs
			}
			result, e := db.UpdateDashboard(ctx, id, patch)
			reply(w, r, result, e)
		}
	case "/workspaces/{wid}/db/widgets":
		if r.Method == "POST" {
			request := widgetRequest{Viz: "table"}
			if !decodeRequest(w, r, newWidgetSchema, &request) {
				return
			}
			if e := h.policy.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
				problem(w, r, e)
				return
			}
			result, e := db.CreateWidget(ctx, dbviewer.NewWidget{WorkspaceID: workspace, ConnectionID: request.ConnectionID, DashboardID: request.DashboardID, Title: request.Title, Statement: request.Statement, Viz: request.Viz, Mapping: jsonOrEmpty(request.Mapping), Options: jsonOrEmpty(request.Options), CreatedBy: user.ID})
			reply(w, r, result, e)
		} else {
			if e := h.policy.roles.Check(ctx, user, workspace, auth.Viewer); e != nil {
				problem(w, r, e)
				return
			}
			var result []dbviewer.Widget
			var e error
			if user.IsRoot {
				result, e = db.ListWidgets(ctx, workspace)
			} else {
				result, e = db.ListWidgetsForUser(ctx, workspace, user.ID)
			}
			reply(w, r, result, e)
		}
	case "/db/widgets/{id}", "/db/widgets/{id}/run":
		var request widgetPatch
		if r.Method == "PATCH" && !decodeRequest(w, r, patchWidgetSchema, &request) {
			return
		}
		widget, e := db.GetWidget(ctx, id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if r.Method == "DELETE" {
			e = h.policy.authorizeDeleteConnection(ctx, user, widget.ConnectionID)
		} else {
			e = db.Authorize(ctx, widget.ConnectionID, user.ID, nil, "db_query")
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		if r.Method == "POST" {
			connection, e := db.GetConnection(ctx, widget.ConnectionID)
			if e == nil {
				e = h.policy.connectionRole(ctx, user, connection, auth.Editor)
			}
			if e != nil {
				problem(w, r, e)
				return
			}
		} else if e = h.policy.roles.Check(ctx, user, widget.WorkspaceID, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		if e = h.policy.ownerOrAdmin(ctx, user, widget.CreatedBy, widget.WorkspaceID); e != nil {
			problem(w, r, e)
			return
		}
		switch r.Method {
		case "POST":
			result, e := db.RunWidget(ctx, id, user.ID)
			reply(w, r, result, e)
		case "DELETE":
			if e = db.DeleteWidget(ctx, id); e != nil {
				problem(w, r, e)
			} else {
				w.WriteHeader(204)
			}
		case "PATCH":
			patch := dbviewer.WidgetPatch{Title: request.Title, Statement: request.Statement, Viz: request.Viz, Mapping: request.Mapping, Options: request.Options}
			if request.DashboardID != nil {
				patch.DashboardID = &request.DashboardID
			}
			result, e := db.UpdateWidget(ctx, id, patch)
			reply(w, r, result, e)
		}
	}
}
