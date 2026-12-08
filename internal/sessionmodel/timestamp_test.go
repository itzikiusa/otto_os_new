package sessionmodel

import (
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"testing"
)

// Chrono serde uses relaxed FromStr input and AutoSi output. In particular,
// persisted SQL's stricter year grammar must not leak into domain JSON.
func TestSessionTimestampJSONMatchesChronoSerdeOracles(t *testing.T) {
	for _, test := range []struct{ name, input, want string }{
		{"milliseconds", "2026-01-02T03:04:05.12Z", "2026-01-02T03:04:05.120Z"},
		{"microseconds", "2026-01-02T03:04:05.00012Z", "2026-01-02T03:04:05.000120Z"},
		{"nanoseconds", "2026-01-02T03:04:05.000000012Z", "2026-01-02T03:04:05.000000012Z"},
		{"leap", "2016-12-31T23:59:60.5Z", "2016-12-31T23:59:60.500Z"},
		{"leap_offset", "2017-01-01T01:59:60.5+02:00", "2016-12-31T23:59:60.500Z"},
		{"extended_year", "+10000-01-02T03:04:05.12Z", "+10000-01-02T03:04:05.120Z"},
		{"negative_year", "-0001-01-02T03:04:05Z", "-0001-01-02T03:04:05Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := map[string]any{"id": "s", "workspace_id": "w", "kind": "agent", "provider": "claude", "title": "fixture", "status": "running", "cwd": "/tmp", "created_by": "u", "created_at": test.input, "last_active_at": test.input, "archived": false, "meta": map[string]any{}}
			raw, e := json.Marshal(payload)
			if e != nil {
				t.Fatal(e)
			}
			var session Session
			if e := json.Unmarshal(raw, &session); e != nil {
				t.Fatal(e)
			}
			encoded, e := json.Marshal(session.Clone())
			if e != nil {
				t.Fatal(e)
			}
			var got map[string]any
			if e := json.Unmarshal(encoded, &got); e != nil {
				t.Fatal(e)
			}
			for _, field := range []string{"created_at", "last_active_at"} {
				if got[field] != test.want {
					t.Fatalf("%s got%q want%q", field, got[field], test.want)
				}
			}
		})
	}
}

func TestSessionLeapIdentityDoesNotNormalizeForLifecycleArithmetic(t *testing.T) {
	leap, e := chronotime.ParseRFC3339("2016-12-31T23:59:60.5Z")
	if e != nil {
		t.Fatal(e)
	}
	ordinary, e := chronotime.ParseRFC3339("2017-01-01T00:00:00.5Z")
	if e != nil {
		t.Fatal(e)
	}
	s := Session{CreatedAt: leap, LastActiveAt: ordinary}
	if !s.CreatedAt.LeapSecond() || s.CreatedAt.Equal(s.LastActiveAt) || !s.CreatedAt.Before(s.LastActiveAt) {
		t.Fatal("leap identity collapsed into ordinary next second")
	}
	if _, e := s.CreatedAt.ToTime(); !errors.Is(e, chronotime.ErrLeapConversion) {
		t.Fatalf("lossy leap conversion did not fail explicitly: %v", e)
	}
	if d := s.LastActiveAt.Sub(s.CreatedAt); d.NumSeconds() != 0 || d.SubsecNanos() != 0 {
		t.Fatalf("source known-leap-only midnight delta changed: %+v", d)
	}
}
