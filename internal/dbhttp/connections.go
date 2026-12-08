package dbhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbviewer"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"strconv"
	"strings"
)

const maxSchemaCountRequestLabels = 512

func invalidSchemaCountsTooMany() error {
	return core.Error{Kind: core.Invalid, Detail: "too many schema count labels (max 512)"}
}

func unsignedField(name string, bits int, typeName string, nullable bool) httpjson.Field {
	kind := httpjson.Uint64
	if bits == 32 {
		kind = httpjson.Uint32
	}
	if bits == 8 {
		kind = httpjson.Uint8
	}
	if typeName == "usize" {
		kind = httpjson.Usize
	}
	return httpjson.Field{Name: name, Kind: kind, Nullable: nullable, Default: true}
}

var pathSchema = httpjson.Schema{Name: "PathReq", Fields: []httpjson.Field{textField("path", true), textField("filter", false), {Name: "approx_row_count", Kind: httpjson.Bool, Default: true}, {Name: "counts", Kind: httpjson.Bool, Default: true}}}
var schemaCountsSchema = httpjson.Schema{Name: "SchemaCountsReq", Fields: []httpjson.Field{textField("path", true), {Name: "labels", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}}}
var graphSchema = httpjson.Schema{Name: "SchemaGraphReq", Fields: []httpjson.Field{textField("schema", true), unsignedField("max_tables", 64, "usize", true)}}
var searchSchema = httpjson.Schema{Name: "ObjectSearchReq", Fields: []httpjson.Field{{Name: "q", Kind: httpjson.String, Default: true}, textField("schema", false), {Name: "scope", Kind: httpjson.String, Default: true}, {Name: "kinds", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}, unsignedField("limit", 64, "usize", false)}}
var planSchema = httpjson.Schema{Name: "QueryPlanReq", Fields: []httpjson.Field{textField("statement", true), textField("node", false)}}
var mcpSchema = httpjson.Schema{Name: "McpQueryReq", Fields: []httpjson.Field{textField("statement", true), uintField("max_rows"), textField("node", false)}}
var cancelSchema = httpjson.Schema{Name: "CancelReq", Fields: []httpjson.Field{textField("query_id", true)}}
var statusSchema = httpjson.Schema{Name: "QueryStatusReq", Fields: []httpjson.Field{textField("query_id", true)}}
var completionSchema = httpjson.Schema{Name: "CompletionContext", Fields: []httpjson.Field{{Name: "prefix", Kind: httpjson.String, Default: true}, {Name: "suffix", Kind: httpjson.String, Default: true}, textField("database", false), textField("node", false)}}
var nlSchema = httpjson.Schema{Name: "NlToSqlReq", Fields: []httpjson.Field{textField("question", true), textField("node", false), unsignedField("max_attempts", 32, "u32", true)}}
var unsavedSchema = httpjson.Schema{Name: "TestUnsavedReq", Fields: []httpjson.Field{textField("connection_id", false), textField("workspace_id", true), {Name: "kind", Kind: httpjson.Enum, Required: true, Variants: []string{"ssh", "mysql", "redis", "mongodb", "clickhouse", "postgres", "custom"}}, {Name: "params", Kind: httpjson.Value, Required: true}, textField("secret", false)}}

type pathRequest struct {
	Path           string  `json:"path"`
	Filter         *string `json:"filter"`
	ApproxRowCount bool    `json:"approx_row_count"`
	Counts         bool    `json:"counts"`
}
type schemaCountsRequest struct {
	Path   string   `json:"path"`
	Labels []string `json:"labels"`
}
type graphRequest struct {
	Schema    string  `json:"schema"`
	MaxTables *uint64 `json:"max_tables"`
}
type idRequest struct {
	QueryID string `json:"query_id"`
}
type nlRequest struct {
	Question    string  `json:"question"`
	Node        *string `json:"node"`
	MaxAttempts *uint32 `json:"max_attempts"`
}
type unsavedRequest struct {
	ConnectionID *string                        `json:"connection_id"`
	WorkspaceID  string                         `json:"workspace_id"`
	Kind         connectionsrepo.ConnectionKind `json:"kind"`
	Params       json.RawMessage                `json:"params"`
	Secret       *string                        `json:"secret"`
}

func historyLimit(w http.ResponseWriter, r *http.Request) (int64, bool) {
	found := false
	result := int64(100)
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		key, value, _ := strings.Cut(pair, "=")
		if formQueryComponent(key) != "limit" {
			continue
		}
		if found {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `limit`")
			return 0, false
		}
		found = true
		value = formQueryComponent(value)
		n, e := strconv.ParseInt(value, 10, 64)
		if e != nil {
			reason := "invalid digit found in string"
			if value == "" {
				reason = "cannot parse integer from empty string"
			} else if num, ok := e.(*strconv.NumError); ok && num.Err == strconv.ErrRange {
				reason = "number too large to fit in target type"
				if strings.HasPrefix(value, "-") {
					reason = "number too small to fit in target type"
				}
			}
			httpjson.Text(w, 400, "Failed to deserialize query string: limit: "+reason)
			return 0, false
		}
		result = max(1, min(1000, n))
	}
	return result, true
}

func (h *handler) connection(w http.ResponseWriter, r *http.Request, route routeSpec, ids map[string]string, user identity.User) {
	ctx := r.Context()
	db := h.o.DB
	id := ids["id"]
	action := strings.TrimPrefix(route.template, "/connections/{id}/db/")
	if action == "import-upload" {
		h.importUpload(w, r, id, user)
		return
	}
	if action == "export" || action == "export-to-path" || action == "import" {
		h.transfer(w, r, id, action, user)
		return
	}
	var query model.QueryRequest
	var path pathRequest
	var countsReq schemaCountsRequest
	var graph graphRequest
	var search model.ObjectSearchReq
	var requestID idRequest
	var completion model.CompletionContext
	var nl nlRequest
	var unsaved unsavedRequest
	limit := int64(100)
	switch action {
	case "query":
		if !decodeRequest(w, r, queryRequestSchema, &query) {
			return
		}
	case "query-plan":
		if !decodeRequest(w, r, planSchema, &query) {
			return
		}
	case "mcp-query":
		if !decodeRequest(w, r, mcpSchema, &query) {
			return
		}
	case "schema/children", "object":
		if !decodeRequest(w, r, pathSchema, &path) {
			return
		}
	case "schema/counts":
		if !decodeRequest(w, r, schemaCountsSchema, &countsReq) {
			return
		}
		if len(countsReq.Labels) > maxSchemaCountRequestLabels {
			problem(w, r, invalidSchemaCountsTooMany())
			return
		}
	case "search-objects":
		if !decodeRequest(w, r, searchSchema, &search) {
			return
		}
	case "schema-graph":
		if !decodeRequest(w, r, graphSchema, &graph) {
			return
		}
	case "cancel":
		if !decodeRequest(w, r, cancelSchema, &requestID) {
			return
		}
	case "query-status":
		if !decodeRequest(w, r, statusSchema, &requestID) {
			return
		}
	case "completion":
		if !decodeRequest(w, r, completionSchema, &completion) {
			return
		}
	case "nl-to-sql":
		if !decodeRequest(w, r, nlSchema, &nl) {
			return
		}
	case "history":
		var accepted bool
		limit, accepted = historyLimit(w, r)
		if !accepted {
			return
		}
	}
	if route.template == "/connections/unsaved/db/test" {
		if !decodeRequest(w, r, unsavedSchema, &unsaved) {
			return
		}
		if e := h.policy.roles.Check(ctx, user, unsaved.WorkspaceID, auth.Editor); e != nil {
			problem(w, r, core.Error{Kind: core.Forbidden, Detail: "editor role required"})
			return
		}
		if unsaved.ConnectionID != nil {
			connection, e := db.GetConnection(ctx, *unsaved.ConnectionID)
			if e == nil {
				e = h.policy.connectionRole(ctx, user, connection, auth.Editor)
			}
			if e != nil {
				problem(w, r, e)
				return
			}
			result, e := db.TestSavedConfig(ctx, *unsaved.ConnectionID, user.ID, unsaved.Kind, unsaved.Params, unsaved.Secret)
			reply(w, r, result, e)
		} else {
			result, e := db.TestConfig(ctx, unsaved.Kind, unsaved.Params, unsaved.Secret)
			reply(w, r, result, e)
		}
		return
	}
	connection, e := db.GetConnection(ctx, id)
	if e != nil {
		problem(w, r, e)
		return
	}
	role := auth.Viewer
	switch action {
	case "test", "query", "cancel", "query-status", "nl-to-sql":
		role = auth.Editor
	}
	if e = h.policy.connectionRole(ctx, user, connection, role); e != nil {
		problem(w, r, e)
		return
	}
	switch action {
	case "test":
		result, e := db.Test(ctx, id, user.ID)
		reply(w, r, result, e)
	case "capabilities":
		result, e := db.Capabilities(ctx, id, user.ID)
		reply(w, r, result, e)
	case "schema":
		result, e := db.SchemaRoot(ctx, id, user.ID)
		reply(w, r, result, e)
	case "schema/children":
		result, e := db.SchemaChildrenWithCounts(ctx, id, user.ID, path.Path, path.Filter, path.Counts)
		reply(w, r, result, e)
	case "schema/counts":
		entries, e := db.SchemaNodeCounts(ctx, id, user.ID, countsReq.Path, countsReq.Labels)
		if e != nil {
			problem(w, r, e)
			return
		}
		writeJSON(w, r, 200, map[string]any{"counts": entries})
	case "search-objects":
		result, e := db.SearchObjects(ctx, id, user.ID, search)
		reply(w, r, result, e)
	case "object":
		result, e := db.ObjectDetail(ctx, id, user.ID, path.Path, path.ApproxRowCount)
		reply(w, r, result, e)
	case "schema-graph":
		cap := uint64(60)
		if graph.MaxTables != nil {
			cap = max(1, min(200, *graph.MaxTables))
		}
		result, e := db.SchemaGraph(ctx, id, user.ID, graph.Schema, int(cap))
		reply(w, r, result, e)
	case "query":
		result, e := db.Run(ctx, id, user.ID, query)
		if e == nil && query.ConfirmWrite && connection.IsWriteGuarded() && db.StatementIsWrite(ctx, model.Engine(connection.Kind), query.Statement) && h.o.OnConfirmedWrite != nil {
			go h.o.OnConfirmedWrite(user, connection, query.Statement)
		}
		reply(w, r, result, e)
	case "query-plan":
		if query.Node != nil {
			value := strings.TrimSpace(*query.Node)
			if value == "" {
				query.Node = nil
			} else {
				query.Node = &value
			}
		}
		result, e := db.QueryPlan(ctx, id, user.ID, query.Statement, query.Node)
		reply(w, r, result, e)
	case "mcp-query":
		result, e := db.RunReadOnly(ctx, id, user.ID, query)
		reply(w, r, result, e)
	case "cancel":
		result, e := db.Cancel(ctx, id, user.ID, requestID.QueryID)
		reply(w, r, result, e)
	case "query-status":
		result, e := db.QueryStatus(ctx, id, user.ID, requestID.QueryID)
		reply(w, r, result, e)
	case "close":
		if e = db.CloseForUser(ctx, id, user.ID); e != nil {
			problem(w, r, e)
		} else {
			writeJSON(w, r, 200, map[string]bool{"closed": true})
		}
	case "completion":
		result, e := db.Completion(ctx, id, user.ID, completion)
		reply(w, r, result, e)
	case "completion/refresh":
		if e = db.RefreshCompletionCache(ctx, id, user.ID); e != nil {
			problem(w, r, e)
		} else {
			w.WriteHeader(204)
		}
	case "history":
		if e = db.Authorize(ctx, id, user.ID, nil, "db_query"); e != nil {
			problem(w, r, e)
			return
		}
		var result []dbviewer.HistoryEntry
		if user.IsRoot {
			result, e = db.ListHistory(ctx, id, limit)
		} else {
			result, e = db.ListHistoryForUser(ctx, id, user.ID, limit)
		}
		reply(w, r, result, e)
	case "history/{entry}":
		result, e := db.GetHistory(ctx, id, user.ID, ids["entry"], user.IsRoot)
		reply(w, r, result, e)
	case "nl-to-sql":
		engine := model.Engine(connection.Kind)
		switch engine {
		case model.Mysql, model.Redis, model.Mongodb, model.Clickhouse, model.Postgres:
		default:
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "connection is not a browsable database"})
			return
		}
		if h.o.Drafter == nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "NL-to-SQL is not configured on this server"})
			return
		}
		summary, _ := db.SchemaSummary(ctx, id, user.ID, nl.Node, 40)
		attempts := uint32(3)
		if nl.MaxAttempts != nil {
			attempts = *nl.MaxAttempts
		}
		result, e := db.DriveNL(ctx, engine, nl.Question, summary, h.o.Drafter, dbviewer.ServiceValidator{DB: db, ConnectionID: id, UserID: user.ID, Node: nl.Node}, attempts)
		reply(w, r, result, e)
	}
}
