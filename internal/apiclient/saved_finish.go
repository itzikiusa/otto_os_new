package apiclient

import (
	"context"
	"strings"
)

func blobValues(blob map[string]string) []string {
	values := make([]string, 0, len(blob))
	for _, value := range blob {
		values = append(values, value)
	}
	return values
}
func savedSecrets(env *Environment, blob map[string]string, auth any) ([]string, []string) {
	names, values := []string{}, []string{}
	if env != nil {
		for _, key := range env.SecretKeys {
			if value, present := blob[key]; present {
				names = append(names, key)
				values = append(values, value)
			}
		}
	}
	object, _ := auth.(map[string]any)
	for _, member := range secretMembers(stringField(object, "type", "none")) {
		if value, ok := object[member].(string); ok && value != "" {
			names = append(names, "auth."+member)
			values = append(values, value)
		}
	}
	return names, values
}

func (e *Executor) finishSavedScripts(ctx context.Context, extras map[string]any, response Response, vars map[string]any) ([]string, []any, error) {
	return e.finishSavedScriptsWith(ctx, extras, response, vars, ScriptSecrets{})
}

func (e *Executor) finishSavedScriptsWith(ctx context.Context, extras map[string]any, response Response, vars map[string]any, secretMask ScriptSecrets) ([]string, []any, error) {
	warnings, tests := []string{}, []any{}
	scripts, _ := extras["scripts"].(map[string]any)
	if code := stringField(scripts, "post", ""); strings.TrimSpace(code) != "" {
		outcome, err := e.postScriptWith(ctx, code, response, vars, secretMask)
		if err != nil {
			return nil, nil, err
		}
		for _, test := range outcome.Tests {
			tests = append(tests, map[string]any{"desc": test.Name, "passed": test.Passed})
		}
		if outcome.Error != nil {
			warnings = append(warnings, "post-response script failed: "+*outcome.Error)
		}
	}
	return warnings, tests, nil
}

func savedSnapshot(saved Request, exec ExecuteRequest, req RunSavedRequestReq, values []string) map[string]any {
	return map[string]any{"request_id": saved.ID, "name": saved.Name, "method": exec.Method, "url": ScrubString(exec.URL, values), "headers": maskRows(exec.Headers), "query": maskRows(exec.Query), "body_mode": exec.BodyMode, "body": ScrubString(exec.Body, values), "auth": RedactAuth(exec.Auth), "environment_id": req.EnvironmentID, "ssh_connection_id": exec.SSHConnectionID}
}

func shapeSavedAgent(response *Response) {
	var cut bool
	response.Body, cut = truncateUTF8(response.Body, 64*1024)
	response.Truncated = response.Truncated || cut
	response.BodyBase64 = ""
}

func scrubSavedJSON(value any, secrets []string) any {
	switch v := value.(type) {
	case string:
		return ScrubString(v, secrets)
	case []any:
		for i, item := range v {
			v[i] = scrubSavedJSON(item, secrets)
		}
	case map[string]any:
		for key, item := range v {
			v[key] = scrubSavedJSON(item, secrets)
		}
	}
	return value
}
