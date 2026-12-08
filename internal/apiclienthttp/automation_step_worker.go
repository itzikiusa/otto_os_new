package apiclienthttp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"otto/internal/apiclient"
)

type automationStepWorkerRequest struct {
	Version int                       `json:"version"`
	Input   automationStepWorkerInput `json:"input"`
}

// Deliberately carries ONLY declared assertions/extractions and scrubbed HTTP
// response outcome fields — never request URL, request headers, auth tokens,
// secret store blobs, environment variables, scripts, or daemon env.
type automationStepWorkerInput struct {
	Op         string  `json:"op"`
	Assertions any     `json:"assertions"`
	Extract    any     `json:"extract"`
	Status     *uint16 `json:"status"`
	DurationMS int64   `json:"duration_ms"`
	Body       any     `json:"body"`
	BodyText   string  `json:"body_text"`
	Headers    any     `json:"headers"`
}

type automationStepWorkerResponse struct {
	Version int                         `json:"version"`
	Output  *automationStepWorkerOutput `json:"output"`
	Error   string                      `json:"error"`
}

type automationStepWorkerOutput struct {
	Assertions []apiclient.AssertionResult `json:"assertions"`
	Updates    map[string]any              `json:"updates"`
	Misses     []string                    `json:"misses"`
}

func pathHasSensitiveSegment(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	if apiclient.IsSensitiveHeader(trimmed) {
		return true
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '.' || r == '[' || r == ']' || r == '"' || r == '\''
	}) {
		if apiclient.IsSensitiveHeader(seg) {
			return true
		}
	}
	return false
}

func outcomeHasSensitiveNonRedactedHeaderValue(raw any) bool {
	rows, ok := raw.([]any)
	if !ok {
		return false
	}
	for i := range rows {
		m, ok := rows[i].(map[string]any)
		if !ok {
			continue
		}
		if key, ok := m["key"].(string); ok && apiclient.IsSensitiveHeader(key) {
			continue
		}
		if val, ok := m["value"].(string); ok && curlValueLooksLikeAuth(val) {
			return true
		}
	}
	return false
}

// stepRequiresHostFallback reports whether any declared assertion or extraction
// requires host-only capabilities (regex "matches" via SQL-AST worker,
// inspecting a sensitive response header, or referencing sensitive/secret-shaped
// paths, variable names, or credential-shaped values that must never cross the
// worker pipe).
func stepRequiresHostFallback(step map[string]any) bool {
	if rawAssertions, exists := step["assertions"]; exists && rawAssertions != nil {
		rows, ok := rawAssertions.([]any)
		if !ok {
			return true
		}
		for i := range rows {
			m, ok := rows[i].(map[string]any)
			if !ok {
				return true
			}
			if op, _ := m["op"].(string); op == "matches" {
				return true
			}
			kind, _ := m["kind"].(string)
			p, _ := m["path"].(string)
			if kind == "header" && apiclient.IsSensitiveHeader(p) {
				return true
			}
			if kind == "json_path" && pathHasSensitiveSegment(p) {
				return true
			}
			if val, ok := m["value"].(string); ok && curlValueLooksLikeAuth(val) {
				return true
			}
		}
	}
	if rawExtracts, exists := step["extract"]; exists && rawExtracts != nil {
		extracts, ok := rawExtracts.([]any)
		if !ok {
			return true
		}
		for i := range extracts {
			m, ok := extracts[i].(map[string]any)
			if !ok {
				return true
			}
			if varName, _ := m["var"].(string); apiclient.IsSensitiveHeader(varName) {
				return true
			}
			p, _ := m["path"].(string)
			if hdr, ok := strings.CutPrefix(strings.TrimSpace(p), "header:"); ok {
				if apiclient.IsSensitiveHeader(hdr) {
					return true
				}
			} else if pathHasSensitiveSegment(p) {
				return true
			}
		}
	}
	return false
}

func declaredStepExtractVars(step map[string]any) map[string]bool {
	allowed := map[string]bool{}
	extracts, ok := step["extract"].([]any)
	if !ok {
		return allowed
	}
	for i := range extracts {
		m, ok := extracts[i].(map[string]any)
		if !ok {
			continue
		}
		if name, _ := m["var"].(string); name != "" {
			allowed[name] = true
		}
	}
	return allowed
}

func declaredStepAssertionCount(step map[string]any) int {
	rows, ok := step["assertions"].([]any)
	if !ok {
		return 0
	}
	return len(rows)
}

// NewProtocolAutomationStepEvaluator builds a stateless apiclient.StepEvaluator
// backed by an injected protocolVersion=1 worker transport (op="automation-step").
// Sensitive response headers are stripped before crossing the pipe; regex or
// sensitive-header checks decline pre-exec for transparent host fallback.
func NewProtocolAutomationStepEvaluator(exchange func(context.Context, []byte) ([]byte, error)) apiclient.StepEvaluator {
	return func(ctx context.Context, step map[string]any, outcome apiclient.StepOutcome) (*apiclient.StepEvaluationResult, error) {
		if exchange == nil {
			return nil, errors.New("automation-step worker exchange not configured")
		}
		if stepRequiresHostFallback(step) || curlJSONHasSensitiveField(outcome.Body) || outcomeHasSensitiveNonRedactedHeaderValue(outcome.Headers) {
			return nil, errors.New("automation-step requires host evaluation")
		}
		payload := automationStepWorkerRequest{
			Version: openAPIWorkerProtocolVersion,
			Input: automationStepWorkerInput{
				Op:         "automation-step",
				Assertions: step["assertions"],
				Extract:    step["extract"],
				Status:     outcome.Status,
				DurationMS: outcome.DurationMS,
				Body:       outcome.Body,
				BodyText:   outcome.BodyText,
				Headers:    redactOpenAPIWorkerHeaders(outcome.Headers),
			},
		}
		frame, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		rawReply, err := exchange(ctx, append(frame, '\n'))
		if err != nil {
			return nil, err
		}
		var reply automationStepWorkerResponse
		if err := json.Unmarshal(rawReply, &reply); err != nil {
			return nil, err
		}
		if reply.Version != openAPIWorkerProtocolVersion || reply.Error != "" || reply.Output == nil {
			return nil, errors.New("automation-step worker declined evaluation")
		}
		if len(reply.Output.Assertions) != declaredStepAssertionCount(step) {
			return nil, errors.New("automation-step worker assertion count mismatch")
		}
		allowedVars := declaredStepExtractVars(step)
		for k := range reply.Output.Updates {
			if !allowedVars[k] {
				return nil, errors.New("automation-step worker returned undeclared extract var")
			}
		}
		assertions := make([]any, 0, len(reply.Output.Assertions))
		passed := true
		for i := range reply.Output.Assertions {
			a := reply.Output.Assertions[i]
			passed = passed && a.Passed
			assertions = append(assertions, map[string]any{
				"desc":   a.Desc,
				"passed": a.Passed,
				"actual": a.Actual,
			})
		}
		misses := reply.Output.Misses
		if misses == nil {
			misses = []string{}
		}
		return &apiclient.StepEvaluationResult{
			Assertions: assertions,
			Passed:     passed,
			Updates:    reply.Output.Updates,
			Misses:     misses,
		}, nil
	}
}

// NewValidatedPackageAutomationStepEvaluator verifies otto-plugin.json,
// non-symlink containment, and executable SHA-256 before running one bounded
// empty-Env stdin/stdout op="automation-step" evaluation.
func NewValidatedPackageAutomationStepEvaluator(versionDir string, timeout time.Duration) apiclient.StepEvaluator {
	return NewProtocolAutomationStepEvaluator(func(ctx context.Context, frame []byte) ([]byte, error) {
		return executeValidatedPackageFrame(ctx, versionDir, timeout, frame)
	})
}

// NewToggledAutomationStepEvaluator returns nil (native host evaluation) when
// disabled or when versionDir is absent.
func NewToggledAutomationStepEvaluator(enabled bool, versionDir string, timeout time.Duration) apiclient.StepEvaluator {
	if !enabled || strings.TrimSpace(versionDir) == "" {
		return nil
	}
	info, err := os.Stat(versionDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	return NewValidatedPackageAutomationStepEvaluator(versionDir, timeout)
}
