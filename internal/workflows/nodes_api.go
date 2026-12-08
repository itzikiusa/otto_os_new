package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

// The schema is the exact ExecuteApiReq source field sequence. This boundary
// receives an already materialized Value, not a second raw HTTP extractor.
var workflowAPIRequestSchema = serdejson.Schema{Name: "ExecuteApiReq", Fields: []serdejson.Field{
	{Name: "method", Kind: serdejson.String, Required: true}, {Name: "url", Kind: serdejson.String, Required: true},
	{Name: "headers", Kind: serdejson.Value, Default: true, Nullable: true}, {Name: "query", Kind: serdejson.Value, Default: true, Nullable: true},
	{Name: "body_mode", Kind: serdejson.String, Default: true}, {Name: "body", Kind: serdejson.String, Default: true},
	{Name: "auth", Kind: serdejson.Value, Default: true, Nullable: true}, {Name: "environment_id", Kind: serdejson.String, Default: true, Nullable: true},
	{Name: "timeout_ms", Kind: serdejson.Uint64, Default: true, Nullable: true}, {Name: "follow_redirects", Kind: serdejson.Bool, Default: true, Nullable: true},
	{Name: "verify_ssl", Kind: serdejson.Bool, Default: true, Nullable: true}, {Name: "vars", Kind: serdejson.Value, Default: true, Nullable: true},
	{Name: "ssh_connection_id", Kind: serdejson.String, Default: true, Nullable: true}, {Name: "confirm_new_host", Kind: serdejson.Bool, Default: true},
}}

// ParseAPIRequest preserves the workflow adapter's legacy/body normalization,
// then delegates typed from_value diagnostics to the shared schema visitor.
func ParseAPIRequest(params json.RawMessage) (apiclient.ExecuteRequest, error) {
	var out apiclient.ExecuteRequest
	value, e := orderedjson.Decode(params)
	if e != nil {
		return out, invalid("api_run: " + e.Error())
	}
	normalized, ok := value.(*orderedjson.Object)
	if !ok {
		return out, invalid("api_run: parameters must be an object")
	}
	if _, ok := normalized.Get("method"); !ok {
		normalized.Set("method", "GET")
	}
	if headers, ok := normalized.Get("headers"); ok {
		if object, ok := headers.(*orderedjson.Object); ok {
			rows := []any{}
			object.Range(func(k string, v any) bool {
				if text, ok := v.(string); ok {
					row := orderedjson.New()
					row.Set("key", k)
					row.Set("value", text)
					rows = append(rows, row)
				}
				return true
			})
			normalized.Set("headers", rows)
		}
	}
	body, _ := normalized.Remove("body")
	_, explicit := normalized.Get("body_mode")
	encoded := ""
	if body != nil {
		if text, ok := body.(string); ok && explicit {
			encoded = text
		} else {
			raw, e := orderedjson.Marshal(body)
			if e != nil {
				return out, invalid("api_run: " + e.Error())
			}
			encoded = string(raw)
		}
	}
	if !explicit {
		mode := "none"
		if encoded != "" {
			mode = "json"
		}
		normalized.Set("body_mode", mode)
	}
	normalized.Set("body", encoded)
	fields, failure := serdejson.ParseContentValue(normalized, workflowAPIRequestSchema)
	if failure != nil {
		return out, invalid("api_run: " + failure.Error())
	}
	raw, e := orderedjson.Marshal(fields)
	if e != nil {
		return out, invalid("api_run: " + e.Error())
	}
	if e = json.Unmarshal(raw, &out); e != nil {
		return out, invalid("api_run: " + e.Error())
	}
	return out, nil
}

// Source resolves the acting identity once at admission: starter, latest graph/
// trigger changer, then creator; repository failures fall back independently.
func (s *Service) runActor(ctx context.Context, runID, fallback string) identity.User {
	acting := fallback
	starter, e := s.o.Store.RunCreatedBy(ctx, runID)
	if e == nil && starter != nil && strings.TrimSpace(*starter) != "" {
		acting = *starter
	} else if changer, e := s.o.Store.RunActingUser(ctx, runID); e == nil && changer != nil {
		acting = *changer
	}
	user, e := identity.New(s.o.Store.db).Get(ctx, acting)
	if e == nil {
		return user
	}
	return identity.User{ID: acting, Username: "workflow", DisplayName: "Workflow", CreatedAt: chronotime.Now()}
}
func (s *Service) executeAPIRun(ctx context.Context, runID string, node Node) (json.RawMessage, []string, error) {
	if s.o.API == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: api_run (actual API-client executor unavailable)")
	}
	req, e := ParseAPIRequest(node.Params)
	if e != nil {
		return nil, nil, e
	}
	run, e := s.o.Store.GetRun(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	s.mu.Lock()
	active := s.budgets[runID]
	s.mu.Unlock()
	var user identity.User
	resolved := false
	if active != nil {
		active.mu.Lock()
		if active.actor != nil {
			user = *active.actor
			resolved = true
		}
		active.mu.Unlock()
	}
	if !resolved {
		wf, e := s.o.Store.DefinitionForRun(ctx, run)
		if e != nil {
			return nil, nil, e
		}
		user = s.runActor(ctx, runID, wf.CreatedBy)
	}
	if e = access.NewRoleChecker(s.o.Store.db).Check(ctx, user, run.WorkspaceID, auth.Editor); e != nil {
		return nil, nil, e
	}
	via := "workflow"
	response, e := s.o.API.ExecuteFor(ctx, run.WorkspaceID, apiclient.Actor{UserID: user.ID, Agent: true, Provenance: &apiclient.RequestProvenance{Agent: true, Via: &via}}, req)
	if e != nil {
		return nil, nil, e
	}
	body, e := orderedjson.Decode([]byte(response.Body))
	if e != nil {
		body = response.Body
	}
	logs := []string{"api_run: HTTP " + strconv.Itoa(int(response.Status))}
	if response.Truncated || response.TooLarge {
		logs = append(logs, "api_run: response body exceeds the API client's inline size limit; inspect truncated/too_large before using it")
	}
	return encodeRaw(struct {
		Status    uint16 `json:"status"`
		Body      any    `json:"body"`
		Truncated bool   `json:"truncated"`
		TooLarge  bool   `json:"too_large"`
	}{response.Status, body, response.Truncated, response.TooLarge}), logs, nil
}
