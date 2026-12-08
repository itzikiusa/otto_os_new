package mcp

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSourceEnvKeysAndSweepRecentBoundary(t *testing.T) {
	if EnvKeyError([]string{"A", "_", "a_b0"}) != "" {
		t.Fatal("valid keys rejected")
	}
	for _, k := range []string{"", "0A", "A-B", "é", "A\nB"} {
		if got := EnvKeyError([]string{k}); !strings.Contains(got, "must be a shell variable name") || !strings.Contains(got, rustDebugString(k)) {
			t.Fatal(got)
		}
	}
	for _, live := range []bool{false, true} {
		if SweepFor(live, nil) != SweepSkip {
			t.Fatal("unused server probed")
		}
		edge := 6 * time.Hour
		if SweepFor(live, &edge) != SweepSkip {
			t.Fatal("boundary changed")
		}
		edge--
		want := SweepProbe
		if live {
			want = SweepPingLive
		}
		if SweepFor(live, &edge) != want {
			t.Fatal("recent selection changed")
		}
	}
}
func TestSourceRowsCapTracksOnlyVisitedArrays(t *testing.T) {
	nested := make([]any, 700)
	large := make([]any, 501)
	large[500] = nested
	value, seen := CapRows(map[string]any{"rows": large, "nested": []any{[]any{1, 2, 3}}})
	result := value.(map[string]any)["rows"].([]any)
	if seen != 501 || len(result) != 501 || result[500] != "[otto: truncated — 501 items, showing first 500]" {
		t.Fatal(seen, len(result))
	}
}
func TestSourceClientConfigHashBoundariesAndSortedMaps(t *testing.T) {
	a := ServerDetail{Transport: "stdio", Command: "cmd", Args: []string{"ab", "c"}, Env: map[string]string{"B": "2", "A": "1"}}
	h := ClientConfigHash(a, nil, nil)
	a.Env = map[string]string{"A": "1", "B": "2"}
	if h != ClientConfigHash(a, nil, nil) {
		t.Fatal("map order changed hash")
	}
	a.Args = []string{"a", "bc"}
	if h == ClientConfigHash(a, nil, nil) {
		t.Fatal("argument boundaries not hashed")
	}
	if ClientConfigHash(a, map[string]string{"T": "synthetic1"}, nil) == ClientConfigHash(a, map[string]string{"T": "synthetic2"}, nil) {
		t.Fatal("rotation failed to invalidate")
	}
	b := a
	b.Headers = map[string]string{"T": "v"}
	a.Env = map[string]string{"T": "v"}
	if ClientConfigHash(a, nil, nil) == ClientConfigHash(b, nil, nil) {
		t.Fatal("env/header tags collapsed")
	}
}

type helperSecrets struct {
	raw   string
	found bool
	err   error
	reads int
}

func (s *helperSecrets) Get(string) (string, bool, error) { s.reads++; return s.raw, s.found, s.err }
func TestSourceGovernedSecretResolutionStrictAndDistinctFromLegacy(t *testing.T) {
	server := ServerDetail{ID: "synthetic", SecretEnvKeys: []string{"TOKEN"}}
	s := &helperSecrets{}
	if _, _, err := ResolveSecrets(server, s); err == nil || s.reads != 0 || !strings.Contains(err.Error(), "not saved") {
		t.Fatal(err, s.reads)
	}
	server.SecretEnvKeys = nil
	if env, headers, err := ResolveSecrets(server, s); err != nil || len(env) != 0 || len(headers) != 0 || s.reads != 0 {
		t.Fatal(err, s.reads)
	}
	server.HasSecret = true
	if _, _, err := ResolveSecrets(server, s); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatal(err)
	}
	s.err = errors.New("synthetic secret diagnostic must not escape")
	if _, _, err := ResolveSecrets(server, s); err == nil || strings.Contains(err.Error(), "diagnostic") || !strings.Contains(err.Error(), "unavailable") {
		t.Fatal(err)
	}
	s.err = nil
	s.found = true
	for _, raw := range []string{`[]`, `null`, `{"env":null}`, `{"headers":{"K":null}}`, `{"env":{},"env":{}}`, `{"env":{"K":"\ud800"}}`} {
		s.raw = raw
		if _, _, err := ResolveSecrets(server, s); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Fatal(raw, err)
		}
	}
	server.SecretEnvKeys = []string{"TOKEN"}
	s.raw = `{}`
	if _, _, err := ResolveSecrets(server, s); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatal(err)
	}
	s.raw = `{"env":{"TOKEN":"synthetic","EXTRA":"also-used"},"headers":{"X-Key":"synthetic"},"ignored":true}`
	env, headers, err := ResolveSecrets(server, s)
	if err != nil || len(env) != 2 || len(headers) != 1 {
		t.Fatal("source resolves all stored keys, not only declared", err)
	}
}
