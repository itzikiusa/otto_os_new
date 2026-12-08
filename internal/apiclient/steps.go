package apiclient

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strings"
)

func failedStep(id, name, message string) RunStepResult {
	return RunStepResult{RequestID: id, Name: name, Assertions: []any{}, Error: &message}
}

// runStep runs under its AutomationEngine's admitted Executor operation. All
// ordinary source failures become report rows; infrastructure/cancel faults
// propagate so an unknown outcome cannot be recorded as a completed send.
func (e *Executor) runStep(ctx context.Context, wid string, step map[string]any, vars map[string]any, pinned *Request, actor string, binding *StepSecretBinding) (RunStepResult, error) {
	id := stringField(step, "request_id", "")
	if err := ctx.Err(); err != nil {
		return RunStepResult{}, err
	}
	var saved Request
	if pinned != nil {
		saved = *pinned
	} else {
		if id == "" {
			return failedStep(id, "", "step is missing request_id"), nil
		}
		// The source distinguishes foreign workspace rows from absent rows.
		request, err := scanRequest(e.repo.store.Reader.QueryRowContext(ctx, "SELECT "+requestColumns+" FROM api_requests WHERE id=?", id))
		if err != nil {
			return failedStep(id, "", fmt.Sprintf("request '%s' not found", id)), nil
		}
		if request.WorkspaceID != wid {
			return failedStep(id, "", fmt.Sprintf("request '%s' not in this workspace", id)), nil
		}
		saved = request
	}
	fail := func(message string) (RunStepResult, error) { return failedStep(id, saved.Name, message), nil }
	// Resolve the saved SSH choice before extras or scripts, matching source.
	// No direct fallback is allowed while the real tunnel capability is absent.
	routeContext, proxy, releaseRoute, err := e.acquireTunnel(ctx, wid, actor, saved.SSHConnectionID)
	if err != nil {
		return fail(err.Error())
	}
	defer releaseRoute()
	ctx = routeContext
	extras, _ := saved.Extras.(map[string]any)
	if transport := stringField(extras, "transport", "http"); transport != "http" {
		return fail(fmt.Sprintf("'%s' requests are not runnable in automations (HTTP only)", transport))
	}
	exec := requestToExecute(saved)
	applyExtrasSettings(extras, &exec)
	var graphql map[string]any
	if exec.BodyMode == "graphql" {
		value, err := parseGraphQLVariables(extras)
		if err != nil {
			return fail(err.Error())
		}
		graphql = value
	}
	stepSecrets := func() ScriptSecrets {
		if binding == nil {
			return ScriptSecrets{}
		}
		return newScriptSecrets(vars, binding.envBlob, binding.secretKeys)
	}
	stepSecretValues := func() []string {
		if binding == nil {
			return nil
		}
		return blobValues(binding.envBlob)
	}
	scripts, _ := extras["scripts"].(map[string]any)
	if code := stringField(scripts, "pre", ""); strings.TrimSpace(code) != "" {
		outcome, err := e.preScriptWith(ctx, code, &exec, vars, stepSecrets())
		if err != nil {
			var ce core.Error
			if errors.As(err, &ce) && ce.Kind == core.Invalid {
				return fail(ScrubString(ce.Detail, stepSecretValues()))
			}
			return RunStepResult{}, err
		}
		if outcome.Error != nil {
			return fail("pre-request script failed: " + ScrubString(*outcome.Error, stepSecretValues()))
		}
	}
	if graphql != nil {
		exec.Body = jsonText(map[string]any{"query": exec.Body, "variables": graphql})
	}
	if binding != nil && binding.enforce {
		host, err := e.unboundStepHost(ctx, wid, exec, vars, binding)
		if err != nil {
			return fail(err.Error())
		}
		if host != "" {
			return fail(hostConflict(host, true).Error())
		}
	}
	if unresolved := unresolvedPlaceholders(exec, vars); len(unresolved) > 0 {
		names := make([]string, len(unresolved))
		for i, name := range unresolved {
			names[i] = "{{" + name + "}}"
		}
		return fail("Not sent: no value for " + strings.Join(names, ", ") + " (set it in the environment, the dataset or an earlier step's extraction)")
	}
	usesEnvSecret := binding != nil && usesEnvironmentSecret(exec, vars, binding.envBlob, binding.secretKeys)
	resolved, err := e.resolveStepAuth(saved.ID, exec.Auth)
	if err != nil {
		return fail(err.Error())
	}
	exec.Auth = resolved
	response, sendErr := e.sendRoutedWith(ctx, wid, actor, exec, vars, false, false, proxy, usesEnvSecret)
	if ctx.Err() != nil {
		return RunStepResult{}, ctx.Err()
	}
	if sendErr != nil {
		assertions, _, err := e.stepAssertions(ctx, step, StepOutcome{})
		if err != nil {
			return RunStepResult{}, err
		}
		result := failedStep(id, saved.Name, sendErr.Error())
		result.Assertions = assertions
		return result, nil
	}
	var body any
	if _, err := serdejson.ParseValue([]byte(response.Body)); err == nil {
		body = decodeValue(response.Body)
	}
	outcome := StepOutcome{Status: &response.Status, DurationMS: response.DurationMS, Body: body, BodyText: response.Body, Headers: response.Headers}
	assertions, passed, misses, err := e.evaluateStepChecks(ctx, step, outcome, vars)
	if err != nil {
		return RunStepResult{}, err
	}
	for _, desc := range misses {
		assertions = append(assertions, map[string]any{"desc": desc, "passed": false, "actual": nil})
	}
	scriptsOK := true
	if code := stringField(scripts, "post", ""); strings.TrimSpace(code) != "" {
		script, err := e.postScriptWith(ctx, code, response, vars, stepSecrets())
		if err != nil {
			return RunStepResult{}, err
		}
		secretValues := stepSecretValues()
		for _, test := range script.Tests {
			scriptsOK = scriptsOK && test.Passed
			assertions = append(assertions, map[string]any{"desc": "script: " + ScrubString(test.Name, secretValues), "passed": test.Passed})
		}
		if script.Error != nil {
			scriptsOK = false
			assertions = append(assertions, map[string]any{"desc": "post-response script error: " + ScrubString(*script.Error, secretValues), "passed": false})
		}
	}
	return RunStepResult{RequestID: id, Name: saved.Name, Status: &response.Status, DurationMS: response.DurationMS, OK: passed && len(misses) == 0 && scriptsOK, Assertions: assertions}, nil
}

func (e *Executor) stepAssertions(ctx context.Context, step map[string]any, outcome StepOutcome) ([]any, bool, error) {
	rows, _ := step["assertions"].([]any)
	result := make([]any, 0, len(rows))
	passed := true
	for _, row := range rows {
		object, _ := row.(map[string]any)
		assertion, err := EvalAssertionWithMatcher(ctx, e.matcher, object, outcome)
		if err != nil {
			return nil, false, err
		}
		passed = passed && assertion.Passed
		result = append(result, map[string]any{"desc": assertion.Desc, "passed": assertion.Passed, "actual": assertion.Actual})
	}
	return result, passed, nil
}
