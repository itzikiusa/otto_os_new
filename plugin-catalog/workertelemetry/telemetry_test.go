package workertelemetry

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampled = `{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}`

func TestSampledInvocationReportsOnlyElapsedTimeAndOutcome(t *testing.T) {
	for _, tt := range []struct {
		ok   bool
		want string
	}{
		{ok: true, want: "ok"},
		{ok: false, want: "error"},
	} {
		result := Start(json.RawMessage(sampled)).Finish(tt.ok)
		if result == nil || string(result.Outcome) != tt.want {
			t.Fatalf("measurement = %+v, want %q", result, tt.want)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 2 || fields["duration_ns"] == nil || fields["outcome"] == nil {
			t.Fatalf("unexpected measurement fields: %s", raw)
		}
		var duration uint64
		if err := json.Unmarshal(fields["duration_ns"], &duration); err != nil || duration == 0 {
			t.Fatalf("expected a positive elapsed measurement, got %s", raw)
		}
	}
}

func TestMissingOrInvalidMetadataIsInert(t *testing.T) {
	cases := map[string]string{
		"missing":             "",
		"null":                "null",
		"string":              `"trace"`,
		"absent traceparent":  `{}`,
		"wrong field casing":  strings.Replace(sampled, "traceparent", "Traceparent", 1),
		"uppercase ID":        strings.Replace(sampled, "4bf9", "4BF9", 1),
		"unsampled":           strings.Replace(sampled, `-01"`, `-00"`, 1),
		"unknown trace flags": strings.Replace(sampled, `-01"`, `-03"`, 1),
		"unknown version":     strings.Replace(sampled, `"00-`, `"ff-`, 1),
		"zero trace ID":       strings.Replace(sampled, "4bf92f3577b34da6a3ce929d0e0e4736", strings.Repeat("0", 32), 1),
		"zero parent ID":      strings.Replace(sampled, "00f067aa0ba902b7", strings.Repeat("0", 16), 1),
		"short parent ID":     strings.Replace(sampled, "00f0", "0", 1),
		"unknown fields":      strings.TrimSuffix(sampled, "}") + `,"path":"/private/file"}`,
		"duplicate fields":    strings.TrimSuffix(sampled, "}") + `,"traceparent":"bad"}`,
		"trailing value":      sampled + ` null`,
		"overlong metadata":   strings.Repeat(" ", 256) + sampled,
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			if result := Start(json.RawMessage(value)).Finish(false); result != nil {
				t.Fatalf("unexpected measurement: %+v", result)
			}
		})
	}
}
