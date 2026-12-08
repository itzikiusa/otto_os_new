package apiclienthttp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"otto/internal/apiclient"
)

func TestProtocolAutomationStepEvaluatorRedactsHeadersDeclinesRegexAndSensitiveChecks(t *testing.T) {
	const (
		markerCookie  = "syn-step-cookie-never-sent"
		markerAPIKey  = "syn-step-apikey-never-sent"
		markerWWWAuth = "syn-step-wwwauth-never-sent"
	)
	statusCode := uint16(200)
	outcome := apiclient.StepOutcome{
		Status:     &statusCode,
		DurationMS: 19,
		Body:       map[string]any{"order": map[string]any{"id": "ord-7"}},
		BodyText:   `{"order":{"id":"ord-7"}}`,
		Headers: []any{
			map[string]any{"key": "X-Trace", "value": "trace-ok"},
			map[string]any{"key": "Set-Cookie", "value": "sid=" + markerCookie},
			map[string]any{"key": "X-Api-Key", "value": markerAPIKey},
			map[string]any{"key": "WWW-Authenticate", "value": "Bearer " + markerWWWAuth},
		},
	}

	var seenFrame string
	var calls int
	eval := NewProtocolAutomationStepEvaluator(func(_ context.Context, frame []byte) ([]byte, error) {
		calls++
		seenFrame = string(frame)
		reply, _ := json.Marshal(map[string]any{
			"version": 1,
			"output": map[string]any{
				"assertions": []map[string]any{{"desc": "Status code equals 200: got 200", "passed": true, "actual": 200}},
				"updates":    map[string]any{"order_id": "ord-7"},
				"misses":     []string{},
			},
		})
		return append(reply, '\n'), nil
	})

	step := map[string]any{
		"assertions": []any{map[string]any{"kind": "status", "op": "eq", "value": 200}},
		"extract":    []any{map[string]any{"var": "order_id", "path": "order.id"}},
	}
	res, err := eval(context.Background(), step, outcome)
	if err != nil || res == nil || !res.Passed || res.Updates["order_id"] != "ord-7" {
		t.Fatalf("expected valid automation-step evaluation, err=%v res=%+v", err, res)
	}
	for _, item := range []struct{ cat, val string }{
		{"set_cookie", markerCookie},
		{"x_api_key", markerAPIKey},
		{"www_authenticate", markerWWWAuth},
	} {
		if strings.Contains(seenFrame, item.val) {
			t.Fatalf("automation-step worker frame leaked sensitive response header category=%s", item.cat)
		}
	}
	if !strings.Contains(seenFrame, "X-Trace") || !strings.Contains(seenFrame, `"op":"automation-step"`) {
		t.Fatal("automation-step worker frame missing expected harmless header or op")
	}

	// Regex "matches" and sensitive-header/path/var checks must decline BEFORE calling exchange (transparent host fallback).
	prevCalls := calls
	for _, hostOnly := range []map[string]any{
		{"assertions": []any{map[string]any{"kind": "body_text", "op": "matches", "value": "^ord"}}},
		{"assertions": []any{map[string]any{"kind": "header", "op": "exists", "path": "Set-Cookie"}}},
		{"assertions": []any{map[string]any{"kind": "json_path", "op": "exists", "path": "auth.access_token"}}},
		{"assertions": []any{map[string]any{"kind": "body_text", "op": "contains", "value": "Bearer syn-expected-secret"}}},
		{"extract": []any{map[string]any{"var": "c", "path": "header:Set-Cookie"}}},
		{"extract": []any{map[string]any{"var": "access_token", "path": "auth.value"}}},
		{"extract": []any{map[string]any{"var": "v", "path": "auth.client_secret"}}},
	} {
		if _, err := eval(context.Background(), hostOnly, outcome); err == nil {
			t.Fatal("expected host-only assertion/extract to decline pre-exec")
		}
	}
	// Sensitive JSON response body fields and non-redacted Bearer/Basic response headers must also decline pre-exec.
	secretBodyOutcome := outcome
	secretBodyOutcome.Body = map[string]any{"access_token": "syn-body-token-never-sent"}
	if _, err := eval(context.Background(), step, secretBodyOutcome); err == nil {
		t.Fatal("expected sensitive JSON response body to decline pre-exec")
	}
	bearerHeaderOutcome := outcome
	bearerHeaderOutcome.Headers = []any{map[string]any{"key": "X-Custom-Session", "value": "Bearer syn-hdr-bearer-never-sent"}}
	if _, err := eval(context.Background(), step, bearerHeaderOutcome); err == nil {
		t.Fatal("expected non-redacted Bearer header value to decline pre-exec")
	}
	if calls != prevCalls {
		t.Fatalf("host-only cases invoked worker exchange unexpectedly: before=%d after=%d", prevCalls, calls)
	}

	// Worker output returning undeclared extract variables or mismatched assertion count must be rejected.
	badUpdatesEval := NewProtocolAutomationStepEvaluator(func(_ context.Context, _ []byte) ([]byte, error) {
		reply, _ := json.Marshal(map[string]any{
			"version": 1,
			"output": map[string]any{
				"assertions": []map[string]any{{"desc": "Status code equals 200: got 200", "passed": true, "actual": 200}},
				"updates":    map[string]any{"order_id": "ord-7", "injected_host": "evil.test"},
				"misses":     []string{},
			},
		})
		return append(reply, '\n'), nil
	})
	if _, err := badUpdatesEval(context.Background(), step, outcome); err == nil {
		t.Fatal("expected undeclared extract var from worker to be rejected")
	}
	badCountEval := NewProtocolAutomationStepEvaluator(func(_ context.Context, _ []byte) ([]byte, error) {
		reply, _ := json.Marshal(map[string]any{
			"version": 1,
			"output": map[string]any{
				"assertions": []map[string]any{},
				"updates":    map[string]any{"order_id": "ord-7"},
				"misses":     []string{},
			},
		})
		return append(reply, '\n'), nil
	})
	if _, err := badCountEval(context.Background(), step, outcome); err == nil {
		t.Fatal("expected mismatched assertion count from worker to be rejected")
	}
}

func TestInstalledAPIWorkerRealBinaryAutomationStepWitness(t *testing.T) {
	versionDir := os.Getenv("OTTO_TEST_API_WORKER_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/private/tmp/otto-api-rc6-focus-repack.abc5978d/generated/active/api/versions/v0.9.6-rc.6"
	}
	if _, err := os.Stat(versionDir); err != nil {
		t.Skip("pinned rc.6 worker versionDir absent:", err)
	}
	t.Setenv("OTTO_TEST_DAEMON_SYNTHETIC_ENV", "syn-step-env-never-leaks")

	statusCode := uint16(200)
	outcome := apiclient.StepOutcome{
		Status:     &statusCode,
		DurationMS: 14,
		Body:       map[string]any{"order": map[string]any{"id": "ord-42", "total": 99}},
		BodyText:   `{"order":{"id":"ord-42","total":99}}`,
		Headers: []any{
			map[string]any{"key": "X-Trace", "value": "trace-ok"},
			map[string]any{"key": "Set-Cookie", "value": "sid=syn-real-worker-cookie-never-sent"},
		},
	}
	step := map[string]any{
		"assertions": []any{
			map[string]any{"kind": "status", "op": "eq", "value": 200},
			map[string]any{"kind": "json_path", "op": "eq", "path": "order.id", "value": "ord-42"},
			map[string]any{"kind": "header", "op": "eq", "path": "X-Trace", "value": "trace-ok"},
			map[string]any{"kind": "body_text", "op": "contains", "value": "ord-42"},
		},
		"extract": []any{
			map[string]any{"var": "order_id", "path": "order.id"},
			map[string]any{"var": "missing_var", "path": "order.absent"},
		},
	}
	eval := NewValidatedPackageAutomationStepEvaluator(versionDir, 3*time.Second)
	res, err := eval(context.Background(), step, outcome)
	if err != nil || res == nil {
		t.Fatalf("real installed worker automation-step failed: err=%v res=%+v", err, res)
	}
	if !res.Passed || len(res.Assertions) != 4 || res.Updates["order_id"] != "ord-42" || len(res.Misses) != 1 {
		t.Fatalf("unexpected real worker automation-step output: %+v", res)
	}
}
