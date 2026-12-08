//go:build !otto_apiclient_disabled

package apiclient

import (
	"context"
	"errors"
	"fmt"
	grpcclient "otto/internal/apiclient/grpc"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strings"
)

type GRPCResolutionOptions struct {
	EnvironmentID  *string
	Vars           any
	ConfirmNewHost bool
}
type GRPCResolution struct {
	URL        string
	Headers    []grpcclient.KV
	Body       *string
	Secrets    []string
	AllowLocal bool
}

// SubstituteGRPCMessage ports the host's Value boundary. It always parses and
// serializes the message, even with no variables; raw engine JSON is distinct.
func SubstituteGRPCMessage(body string, vars map[string]any) (string, error) {
	if strings.TrimSpace(body) == "" {
		body = "{}"
	}
	value, e := orderedjson.Decode([]byte(body))
	if e != nil {
		// This source boundary uses plain serde_json::from_str, rather than
		// serde_path_to_error. Preserve the typed diagnostic and coordinates
		// without the shared parser's enclosing field/index path attribution.
		detail := e.Error()
		var parsed *serdejson.Error
		if errors.As(e, &parsed) {
			detail = fmt.Sprintf("%s at line %d column %d", parsed.Message, parsed.Line, parsed.Column)
		}
		return "", invalid("Invalid gRPC message JSON: " + detail)
	}
	var visit func(any) any
	visit = func(v any) any {
		switch x := v.(type) {
		case string:
			return Substitute(x, vars)
		case []any:
			for i, item := range x {
				x[i] = visit(item)
			}
			return x
		case *orderedjson.Object:
			x.Range(func(k string, item any) bool { x.Set(k, visit(item)); return true })
			return x
		default:
			return v
		}
	}
	raw, e := orderedjson.Marshal(visit(value))
	if e != nil {
		return "", internalGRPC(e)
	}
	return string(raw), nil
}
func internalGRPC(e error) error { return core.Error{Kind: core.Internal, Detail: e.Error()} }

func (e *Executor) ResolveGRPC(parent context.Context, wid string, actor Actor, url string, metadata []grpcclient.KV, body *string, options GRPCResolutionOptions) (GRPCResolution, error) {
	ctx, done, err := e.operation(parent)
	if err != nil {
		return GRPCResolution{}, err
	}
	defer done()
	// Source workspace_allows_local maps failed/missing settings to false.
	allowLocal, _ := e.localAllowed(ctx, wid)
	vars, env, blob, err := e.repo.environmentState(ctx, wid, options.EnvironmentID, true, e)
	if err != nil {
		return GRPCResolution{}, err
	}
	bindVars := cloneObject(vars)
	if options.Vars != nil {
		overrides, ok := options.Vars.(map[string]any)
		if ordered, isOrdered := options.Vars.(*orderedjson.Object); isOrdered && ordered != nil {
			overrides = map[string]any{}
			ordered.Range(func(k string, v any) bool { overrides[k] = v; return true })
			ok = true
		}
		if !ok {
			return GRPCResolution{}, invalid("vars must be a JSON object")
		}
		for k, v := range overrides {
			vars[k] = v
		}
	}
	rows := []any{}
	for _, kv := range metadata {
		rows = append(rows, map[string]any{"key": kv.Key, "value": kv.Value})
	}
	probe := ExecuteRequest{Method: "POST", URL: url, Headers: rows, BodyMode: "json", Auth: map[string]any{"type": "none"}, ConfirmNewHost: options.ConfirmNewHost}
	if body != nil {
		probe.Body = *body
	}
	if err = e.authorizeSecrets(ctx, wid, actor, probe, vars, bindVars, env, blob); err != nil {
		return GRPCResolution{}, err
	}
	out := GRPCResolution{URL: url, Headers: append([]grpcclient.KV{}, metadata...), Secrets: []string{}, AllowLocal: allowLocal}
	for _, secret := range blob {
		out.Secrets = append(out.Secrets, secret)
	}
	if body != nil {
		resolved, err := SubstituteGRPCMessage(*body, vars)
		if err != nil {
			return GRPCResolution{}, err
		}
		out.Body = &resolved
	}
	out.URL = Substitute(url, vars)
	for i := range out.Headers {
		out.Headers[i].Key = Substitute(out.Headers[i].Key, vars)
		out.Headers[i].Value = Substitute(out.Headers[i].Value, vars)
	}
	return out, nil
}
func ScrubGRPCError(err error, values []string) error {
	var c core.Error
	if errors.As(err, &c) && (c.Kind == core.Invalid || c.Kind == core.Upstream) {
		c.Detail = ScrubString(c.Detail, values)
		return c
	}
	return err
}

// ScrubGRPCResponse reuses the existing source response scrub policy. The gRPC
// engine's concrete metadata rows are adapted without changing their wire shape.
func ScrubGRPCResponse(response *grpcclient.Response, values []string) {
	headers := response.Headers
	if rows, ok := headers.([]map[string]string); ok {
		converted := []any{}
		for _, row := range rows {
			m := map[string]any{}
			for k, v := range row {
				m[k] = v
			}
			converted = append(converted, m)
		}
		headers = converted
	}
	trace := make([]TraceStep, len(response.Trace))
	for i, t := range response.Trace {
		trace[i] = TraceStep{Label: t.Label, Detail: t.Detail, MS: t.MS, Level: t.Level}
	}
	adapted := Response{Body: response.Body, Headers: headers, Trace: trace}
	scrubResponse(&adapted, values)
	response.Body = adapted.Body
	response.Headers = adapted.Headers
	for i := range response.Trace {
		response.Trace[i].Detail = adapted.Trace[i].Detail
	}
}
