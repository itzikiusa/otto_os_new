package apiclient

import "testing"

func TestAPI359AgentResponseScrubPreservesShape(t *testing.T) {
	const inert = "synthetic-test-value"
	response := Response{
		Status:  200,
		Body:    "prefix " + inert + " suffix",
		Headers: []any{map[string]any{"key": "X-Synthetic", "value": inert}, map[string]any{"key": "X-Harmless", "value": "keep"}, map[string]any{"key": "Set-Cookie", "value": "synthetic-cookie"}},
		Trace:   []TraceStep{{Label: "response", Detail: "returned " + inert}},
	}
	scrubResponse(&response, []string{inert})
	if response.Status != 200 || response.Body != "prefix "+SecretMask+" suffix" ||
		response.Trace[0].Label != "response" || response.Trace[0].Detail != "returned "+SecretMask {
		t.Fatal("redaction changed response shape or retained synthetic data")
	}
	for key, want := range map[string]string{"X-Synthetic": SecretMask, "X-Harmless": "keep", "Set-Cookie": SecretMask} {
		if value, ok := HeaderValue(response.Headers, key); !ok || value != want {
			t.Fatalf("unexpected redaction for %s", key)
		}
	}
}
