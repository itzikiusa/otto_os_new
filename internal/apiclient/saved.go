package apiclient

import (
	"context"
	"fmt"
	"otto/internal/core"
	"strings"
)

// RunSaved executes persisted HTTP configuration in source order. Actor is
// trusted host metadata; neither request JSON nor script output can grant it.
func (e *Executor) RunSaved(parent context.Context, wid, id string, actor Actor, req RunSavedRequestReq) (RunSavedRequestResp, error) {
	ctx, done, err := e.operation(parent)
	if err != nil {
		return RunSavedRequestResp{}, err
	}
	defer done()
	saved, err := e.repo.GetRequest(ctx, wid, id)
	if err != nil {
		return RunSavedRequestResp{}, err
	}
	extras, _ := saved.Extras.(map[string]any)
	transport := stringField(extras, "transport", "http")
	if transport != "http" {
		return RunSavedRequestResp{}, invalid(fmt.Sprintf("'%s' requests are not runnable through saved execute (HTTP only)", transport))
	}
	exec := requestToExecute(saved)
	applyExtrasSettings(extras, &exec)
	var graphql map[string]any
	if exec.BodyMode == "graphql" {
		graphql, err = parseGraphQLVariables(extras)
		if err != nil {
			return RunSavedRequestResp{}, invalid(err.Error())
		}
	}
	if req.TimeoutMS != nil {
		value := *req.TimeoutMS
		exec.TimeoutMS = &value
	}
	if exec.TimeoutMS != nil {
		value := max(uint64(1), min(*exec.TimeoutMS, uint64(60000)))
		exec.TimeoutMS = &value
	}
	vars, env, envBlob, err := e.repo.environmentState(ctx, wid, req.EnvironmentID, true, e)
	if err != nil {
		return RunSavedRequestResp{}, err
	}
	originalVars := cloneObject(vars)
	if req.Vars != nil {
		overrides, ok := req.Vars.(map[string]any)
		if !ok {
			return RunSavedRequestResp{}, invalid("vars must be a JSON object")
		}
		if err = CheckOverrideVars(overrides); err != nil {
			return RunSavedRequestResp{}, invalid(err.Error())
		}
		for key, value := range overrides {
			vars[key] = value
		}
	}
	var secretKeys []string
	if env != nil {
		secretKeys = env.SecretKeys
	}
	scripts, _ := extras["scripts"].(map[string]any)
	if code := stringField(scripts, "pre", ""); strings.TrimSpace(code) != "" {
		secretMask := newScriptSecrets(vars, envBlob, secretKeys)
		outcome, err := e.preScriptWith(ctx, code, &exec, vars, secretMask)
		if err != nil {
			return RunSavedRequestResp{}, err
		}
		if outcome.Error != nil {
			return RunSavedRequestResp{}, invalid("pre-request script failed: " + ScrubString(*outcome.Error, blobValues(envBlob)))
		}
	}
	if graphql != nil {
		exec.Body = jsonText(map[string]any{"query": exec.Body, "variables": graphql})
	}
	method := asciiUpper(exec.Method)
	resolved := ScrubString(Substitute(exec.URL, vars), blobValues(envBlob))
	if !safeSavedMethod(method) && !req.Confirm {
		return RunSavedRequestResp{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("needs_confirm=method: %s '%s' → %s is not a safe method; re-send with confirm:true", method, saved.Name, resolved)}
	}
	if _, agentAuthored := extras["agent"].(map[string]any); agentAuthored && !req.ConfirmNewHost {
		if target := hostOf(Substitute(exec.URL, vars)); target != "" {
			known, err := e.repo.knownSavedHost(ctx, wid, target, vars)
			if err != nil {
				return RunSavedRequestResp{}, err
			}
			if !known {
				return RunSavedRequestResp{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("needs_confirm=new_host: host '%s' is not used by any human-authored request or run in this workspace; re-send with confirm_new_host:true", target)}
			}
		}
	}
	exec.ConfirmNewHost = req.ConfirmNewHost
	if err = e.authorizeSecrets(ctx, wid, actor, exec, vars, originalVars, env, envBlob); err != nil {
		return RunSavedRequestResp{}, err
	}
	usesEnvSecret := env != nil && usesEnvironmentSecret(exec, vars, envBlob, env.SecretKeys)
	exec.Auth, _, err = e.resolveAuth(ctx, wid, exec.Auth)
	if err != nil {
		return RunSavedRequestResp{}, err
	}
	names, values := savedSecrets(env, envBlob, exec.Auth)
	resolved = ScrubString(Substitute(exec.URL, vars), values)
	snapshot := savedSnapshot(saved, exec, req, values)
	response, err := e.sendAttachedWith(ctx, wid, actor.UserID, exec, vars, false, true, usesEnvSecret)
	if err != nil {
		message := ScrubString(err.Error(), values)
		e.recordSavedHistory(ctx, wid, method, resolved, actor, saved.ID, snapshot, nil, map[string]any{"error": message})
		return RunSavedRequestResp{}, core.Error{Kind: core.Upstream, Detail: message}
	}
	warnings, tests, err := e.finishSavedScriptsWith(ctx, extras, response, vars, newScriptSecrets(vars, envBlob, secretKeys))
	if err != nil {
		return RunSavedRequestResp{}, err
	}
	scrubResponse(&response, values)
	if req.Shape != nil && *req.Shape == "agent" {
		shapeSavedAgent(&response)
	}
	var claims any
	if req.DecodeJWT == nil || *req.DecodeJWT {
		if found := jwtClaims(response.Body); found != nil {
			claims = found
			response.Body = maskJWTs(response.Body)
			if rows, ok := response.Headers.([]any); ok {
				for _, row := range rows {
					if object, ok := row.(map[string]any); ok {
						if text, ok := object["value"].(string); ok {
							object["value"] = maskJWTs(text)
						}
					}
				}
			}
		}
	}
	historyCopy := historyResponse(response, nil)
	historyID := e.recordSavedHistory(ctx, wid, method, resolved, actor, saved.ID, snapshot, &response, historyCopy)
	result := RunSavedRequestResp{HistoryID: historyID, RequestID: saved.ID, Name: saved.Name, Response: response, Resolved: ResolvedRequest{Method: method, URL: resolved, SecretsUsed: names}, JWTClaims: claims, Warnings: warnings, ScriptTests: tests}
	if env != nil {
		result.Resolved.EnvironmentID = &env.ID
		result.Resolved.Environment = &env.Name
	}
	// Source scrubs the complete response after shaping, including script test
	// names/warnings and safe claims, not just the HTTP body and headers.
	scrubbed := scrubSavedJSON(decodeValue(jsonText(result)), values)
	if err := decodeWireValue([]byte(jsonText(scrubbed)), &result); err != nil {
		return RunSavedRequestResp{}, core.Error{Kind: core.Internal, Detail: err.Error()}
	}
	return result, nil
}

func asciiUpper(text string) string {
	raw := []byte(text)
	for i, b := range raw {
		if b >= 'a' && b <= 'z' {
			raw[i] -= 'a' - 'A'
		}
	}
	return string(raw)
}
func safeSavedMethod(method string) bool {
	return method == "GET" || method == "HEAD" || method == "OPTIONS"
}
