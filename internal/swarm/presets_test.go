package swarm

import (
	"reflect"
	"sort"
	"testing"
)

func TestSourceEmbeddedPresetRosterBudgetsAndStableCopies(t *testing.T) {
	expected := map[string]int{"engineering-squad": 8, "po-team": 4, "product-studio": 7, "research-lab": 6, "security-audit": 6, "startup-pod": 6}
	out := ListPresets()
	if len(out) != 6 {
		t.Fatal(len(out))
	}
	names := []string{}
	for _, p := range out {
		want, ok := expected[p.Slug]
		if !ok || len(p.Agents) != want || p.MaxTotalRuns == nil || *p.MaxTotalRuns != 3000 || p.MaxRuntimeSecs == nil || *p.MaxRuntimeSecs != 14400 || p.MaxAttempts == nil || *p.MaxAttempts != 3 || p.MaxCostUSD != nil {
			t.Fatal(p)
		}
		names = append(names, p.Name)
		if p.Slug == "engineering-squad" && p.MaxParallelSessions != 4 {
			t.Fatal(p)
		}
		keys := map[string]bool{}
		for _, a := range p.Agents {
			keys[a.Key] = true
		}
		for _, a := range p.Agents {
			if a.ReportsTo != nil && !keys[*a.ReportsTo] {
				t.Fatal("unknown manager key", p.Slug, a)
			}
		}
	}
	if !sort.StringsAreSorted(names) {
		t.Fatal(names)
	}
	out[0].Name = "changed"
	out[0].Agents[0].Name = "changed"
	*out[0].MaxTotalRuns = 0
	again := ListPresets()
	if again[0].Name == "changed" || again[0].Agents[0].Name == "changed" || *again[0].MaxTotalRuns != 3000 {
		t.Fatal("mutable embedded source summary")
	}
}
func TestSourcePresetAbsentVersusExplicitNullDefaults(t *testing.T) {
	base := "slug: private\nname: Private\ndescription: Private fixture\nagents: []\n"
	a, e := parsePreset([]byte(base))
	if e != nil || a.MaxParallelSessions != 3 || a.MaxTotalRuns == nil || *a.MaxTotalRuns != DefaultMaxTotalRuns || a.MaxRuntimeSecs == nil || *a.MaxRuntimeSecs != DefaultMaxRuntimeSecs || a.MaxAttempts == nil || *a.MaxAttempts != DefaultMaxAttempts {
		t.Fatal(a, e)
	}
	b, e := parsePreset([]byte(base + "max_total_runs: null\nmax_runtime_secs: null\nmax_attempts: null\n"))
	if e != nil || b.MaxTotalRuns != nil || b.MaxRuntimeSecs != nil || b.MaxAttempts != nil {
		t.Fatal(b, e)
	}
	if _, e = parsePreset([]byte("slug: broken\nagents: []\n")); e == nil {
		t.Fatal("source required preset fields ignored")
	}
}
func TestSourcePresetProviderFallbackDoesNotRewriteAvailableNames(t *testing.T) {
	if mapProvider("claude", []string{"claude", "codex"}, "codex") != "claude" || mapProvider("missing", []string{"codex"}, "codex") != "codex" || mapProvider("Claude", []string{"claude"}, "codex") != "codex" || mapProvider("missing", nil, "") != "" {
		t.Fatal("source exact membership/fallback")
	}
	a, _ := parsePreset([]byte("slug: test\nname: Test\ndescription: Test\nagents:\n  - key: agent\n    name: A\n    title: T\n    provider: claude\n    skills:\n      - name: skill\n    schedule:\n      cadence: daily\n      at: '09:00'\n      enabled: true\n"))
	if len(a.Agents) != 1 || len(a.Agents[0].Skills) != 1 || a.Agents[0].Skills[0].MustUse {
		t.Fatal(a)
	}
	if !reflect.DeepEqual(a.Agents[0].Schedule, map[string]any{"cadence": "daily", "at": "09:00", "enabled": true}) {
		t.Fatal(a.Agents[0].Schedule)
	}
}
