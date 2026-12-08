package apiclient

import (
	"context"
	"encoding/json"
	"otto/internal/apiclient/scripts"
	"otto/internal/core"
)

func scriptVars(vars map[string]any) map[string]string {
	out := make(map[string]string, len(vars))
	for key, value := range vars {
		out[key] = valueString(value)
	}
	return out
}

func applyScriptVars(vars map[string]any, outcome scripts.Outcome) {
	if outcome.Error == nil {
		MergeStringVars(vars, outcome.Vars)
	}
}

func (e *Executor) preScript(ctx context.Context, code string, exec *ExecuteRequest, vars map[string]any) (scripts.Outcome, error) {
	return e.preScriptWith(ctx, code, exec, vars, ScriptSecrets{})
}

func (e *Executor) preScriptWith(ctx context.Context, code string, exec *ExecuteRequest, vars map[string]any, secretMask ScriptSecrets) (scripts.Outcome, error) {
	if e.scripts == nil {
		return scripts.Outcome{}, core.Error{Kind: core.Upstream, Detail: "confined API request scripts are not configured"}
	}
	before := scripts.Request{Method: exec.Method, URL: exec.URL, Headers: []byte(requestValueText(exec.Headers, exec.valueOrder.headers)), Body: exec.Body}
	outcome, err := e.scripts.RunPre(ctx, code, before, secretMask.scriptVars(vars))
	if err != nil || outcome.Error != nil {
		return outcome, err
	}
	if err := applyPreScriptOutcome(code, before, exec, vars, outcome, secretMask); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func restoreScriptVars(outVars map[string]string, secretMask ScriptSecrets) map[string]string {
	restored := make(map[string]string, len(outVars))
	for k, v := range outVars {
		restored[k] = v
	}
	secretMask.restore(restored)
	return restored
}

func applyPreScriptOutcome(code string, before scripts.Request, exec *ExecuteRequest, vars map[string]any, outcome scripts.Outcome, secretMask ScriptSecrets) error {
	if err := secretMask.checkPre(code, before, outcome); err != nil {
		return invalid(err.Error())
	}
	if mutated := outcome.Request; mutated != nil {
		order, decodeErr := captureRequestValues(map[string]json.RawMessage{"headers": mutated.Headers})
		if decodeErr != nil {
			return decodeErr
		}
		exec.Method, exec.URL, exec.Body = mutated.Method, mutated.URL, mutated.Body
		exec.valueOrder.headers = order.headers
		exec.Headers = publicRequestValue(order.headers)
	}
	if outcome.Error == nil {
		MergeStringVars(vars, restoreScriptVars(outcome.Vars, secretMask))
	}
	return nil
}

func (e *Executor) postScript(ctx context.Context, code string, response Response, vars map[string]any) (scripts.Outcome, error) {
	return e.postScriptWith(ctx, code, response, vars, ScriptSecrets{})
}

func (e *Executor) postScriptWith(ctx context.Context, code string, response Response, vars map[string]any, secretMask ScriptSecrets) (scripts.Outcome, error) {
	if e.scripts == nil {
		return scripts.Outcome{}, core.Error{Kind: core.Upstream, Detail: "confined API request scripts are not configured"}
	}
	headers := map[string]string{}
	if rows, ok := response.Headers.([]any); ok {
		for _, row := range rows {
			object, _ := row.(map[string]any)
			if key := stringField(object, "key", ""); key != "" {
				headers[asciiLower(key)] = stringField(object, "value", "")
			}
		}
	}
	outcome, err := e.scripts.RunPost(ctx, code, scripts.Response{Code: response.Status, Status: response.StatusText, ResponseTime: response.DurationMS, Headers: headers, BodyText: response.Body}, secretMask.scriptVars(vars))
	if err == nil {
		applyPostScriptOutcome(vars, outcome, secretMask)
	}
	return outcome, err
}

func applyPostScriptOutcome(vars map[string]any, outcome scripts.Outcome, secretMask ScriptSecrets) {
	if outcome.Error == nil {
		MergeStringVars(vars, restoreScriptVars(outcome.Vars, secretMask))
	}
}

// Rust to_ascii_lowercase deliberately leaves non-ASCII text unchanged.
func asciiLower(text string) string {
	raw := []byte(text)
	for i, b := range raw {
		if b >= 'A' && b <= 'Z' {
			raw[i] += 'a' - 'A'
		}
	}
	return string(raw)
}
