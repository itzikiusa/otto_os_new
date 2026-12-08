//go:build !otto_apiclient_disabled

package apiclienthttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/apiclient"
	grpcclient "otto/internal/apiclient/grpc"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"reflect"
	"unicode/utf8"
)

// GRPCOptions borrows the exact REST executor/state and the host-owned gRPC
// engine. There is no second environment/secret cache or default policy.
type GRPCOptions struct {
	Store    *state.Store
	Executor *apiclient.Executor
	Engine   *grpcclient.Engine
	Resolve  func(*http.Request) (auth.Context, error)
	Policy   Policy
}
type grpcHandler struct{ o GRPCOptions }

func nilGRPCDependency(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	}
	return false
}
func NewGRPC(o GRPCOptions) (http.Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Executor == nil || o.Engine == nil || o.Resolve == nil || nilGRPCDependency(o.Policy) || o.Executor.State() != o.Store {
		return nil, errors.New("gRPC HTTP requires the actual shared executor/state, engine, authentication and policy")
	}
	return &grpcHandler{o}, nil
}

var grpcKVSchema = httpjson.Schema{Name: "KV", Fields: []httpjson.Field{{Name: "key", Kind: httpjson.String, Default: true}, {Name: "value", Kind: httpjson.String, Default: true}}}

func grpcSchema(operation string) httpjson.Schema {
	if operation == "describe" {
		return httpjson.Schema{Name: "GrpcDescribeReq", Fields: []httpjson.Field{{Name: "proto", Kind: httpjson.String, Default: true}}}
	}
	options := httpjson.Schema{Name: "GrpcOptions", Fields: []httpjson.Field{{Name: "environment_id", Kind: httpjson.String, Default: true, Nullable: true}, {Name: "vars", Kind: httpjson.Value, Default: true, Nullable: true}, {Name: "confirm_new_host", Kind: httpjson.Bool, Default: true}}}
	request := httpjson.Schema{Name: "GrpcReflectReq", Flatten: &options, Fields: []httpjson.Field{{Name: "url", Kind: httpjson.String, Required: true}}}
	if operation == "invoke" {
		request.Name = "GrpcInvokeReq"
		request.Fields = append(request.Fields, httpjson.Field{Name: "proto", Kind: httpjson.String, Default: true}, httpjson.Field{Name: "method", Kind: httpjson.String, Required: true}, httpjson.Field{Name: "body", Kind: httpjson.String, Default: true}, httpjson.Field{Name: "timeout_ms", Kind: serdejson.Uint64, Default: true, Nullable: true})
	}
	request.Fields = append(request.Fields, httpjson.Field{Name: "headers", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &grpcKVSchema}})
	wrapper := "WorkspaceGrpcReflect"
	if operation == "invoke" {
		wrapper = "WorkspaceGrpcInvoke"
	}
	return httpjson.Schema{Name: wrapper, Flatten: &request}
}
func (h *grpcHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	wid, operation, pattern := grpcRoute(r.URL.EscapedPath())
	if pattern == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, pattern)
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	actor, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if actor.MCPOnly {
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return
	}
	if actor.Scope != nil {
		message := "share token is scoped to a single session"
		if actor.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: message})
		return
	}
	if e = h.o.Policy.Authorize(r, actor, pattern); e != nil {
		problem(w, r, e)
		return
	}
	wid, e = url.PathUnescape(wid)
	if e != nil || !utf8.ValidString(wid) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in path")
		return
	}
	fields, ok := httpjson.Decode(w, r, grpcSchema(operation))
	if !ok {
		return
	}
	// All source body extraction finishes before require_ws_role in the handler.
	if e = h.o.Policy.Workspace(r.Context(), actor, wid, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	stringField := func(key string) string {
		var value string
		if raw, ok := fields[key]; ok {
			_ = json.Unmarshal(raw, &value)
		}
		return value
	}
	if operation == "describe" {
		reply, e := h.o.Engine.Describe(r.Context(), grpcclient.DescribeRequest{Proto: stringField("proto")})
		respond(w, r, reply, e)
		return
	}
	var headers []grpcclient.KV
	headers = []grpcclient.KV{}
	if raw, ok := fields["headers"]; ok {
		if e = json.Unmarshal(raw, &headers); e != nil {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "validated gRPC metadata could not be decoded"})
			return
		}
	}
	var options apiclient.GRPCResolutionOptions
	if raw, ok := fields["environment_id"]; ok {
		_ = json.Unmarshal(raw, &options.EnvironmentID)
	}
	if raw, ok := fields["confirm_new_host"]; ok {
		_ = json.Unmarshal(raw, &options.ConfirmNewHost)
	}
	if raw, ok := fields["vars"]; ok {
		options.Vars, e = orderedjson.Decode(raw)
		if e != nil {
			problem(w, r, e)
			return
		}
	}
	provenance := requestProvenance(r)
	agent := isAgentCredential(actor, provenance)
	var body *string
	if operation == "invoke" {
		value := stringField("body")
		body = &value
	}
	resolved, e := h.o.Executor.ResolveGRPC(r.Context(), wid, apiclient.Actor{UserID: actor.EffectiveUser.ID, Agent: agent, Provenance: &provenance}, stringField("url"), headers, body, options)
	if e != nil {
		problem(w, r, e)
		return
	}
	policy := grpcclient.Policy{AllowLocal: resolved.AllowLocal}
	if operation == "reflect" {
		reply, e := h.o.Engine.Reflect(r.Context(), grpcclient.ReflectRequest{URL: resolved.URL, Headers: resolved.Headers}, policy)
		respond(w, r, reply, apiclient.ScrubGRPCError(e, resolved.Secrets))
		return
	}
	var timeoutMS *uint64
	if raw, ok := fields["timeout_ms"]; ok && string(raw) != "null" {
		var n uint64
		if e = json.Unmarshal(raw, &n); e == nil {
			timeoutMS = &n
		}
	}
	request := grpcclient.InvokeRequest{URL: resolved.URL, Proto: stringField("proto"), Method: stringField("method"), Headers: resolved.Headers, Body: *resolved.Body, TimeoutMS: timeoutMS}
	reply, e := h.o.Engine.Invoke(r.Context(), request, policy)
	if e != nil {
		problem(w, r, apiclient.ScrubGRPCError(e, resolved.Secrets))
		return
	}
	if agent {
		apiclient.ScrubGRPCResponse(&reply, resolved.Secrets)
	}
	respond(w, r, reply, nil)
}
