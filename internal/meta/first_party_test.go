package meta

import (
	"context"
	"net/http"
	"testing"
)

func TestMetaFirstPartyFreshBasicFullAndUpgradePreservation(t *testing.T) {
	authHeaders := http.Header{"Authorization": []string{"Bearer full-account-token"}}

	// 1. Fresh Basic on Go host without installed UI host: compatibility_fallback=true
	// so Agents+Threads mount via bundled chunks while all 19 unselected plugins stay
	// explicit false (unavailable) and desktop_default_route="threads" is advertised.
	basicChoices := map[string]any{"agents": true, "threads": true, "git": false, "vault": false, "not-a-plugin": true}
	s, _, settings, _, _, _ := serviceFixture(1)
	settings.values[FirstPartyDistributionKey] = map[string]any{
		"profile_existed": false,
		"seed_complete":   true,
		"default_route":   "threads",
		"choices":         basicChoices,
	}
	got, err := s.Meta(context.Background(), authHeaders)
	if err != nil {
		t.Fatal(err)
	}
	if got.FirstPartyProfile == nil || !got.FirstPartyProfile.CompatibilityFallback {
		t.Fatalf("expected compatibility_fallback=true without InstalledUIHost: %+v", got.FirstPartyProfile)
	}
	if !got.FirstPartyProfile.Choices["agents"] || !got.FirstPartyProfile.Choices["threads"] || got.FirstPartyProfile.Choices["git"] || got.FirstPartyProfile.Choices["vault"] {
		t.Fatalf("fresh Basic choices mismatch: %+v", got.FirstPartyProfile.Choices)
	}
	if _, leaked := got.FirstPartyProfile.Choices["not-a-plugin"]; leaked {
		t.Fatalf("unknown slug leaked into first_party_profile: %+v", got.FirstPartyProfile.Choices)
	}
	if got.DesktopDefaultRoute == nil || *got.DesktopDefaultRoute != "threads" {
		t.Fatalf("expected desktop_default_route=threads for fresh Basic, got %v", got.DesktopDefaultRoute)
	}

	// 2. Strict InstalledUIHost=true + ThreadsUIAvailable: compatibility_fallback flips to false.
	s.dependencies.InstalledUIHost = true
	s.dependencies.ThreadsUIAvailable = func(context.Context) bool { return false }
	gotStrictNoThreads, err := s.Meta(context.Background(), authHeaders)
	if err != nil {
		t.Fatal(err)
	}
	if gotStrictNoThreads.FirstPartyProfile == nil || gotStrictNoThreads.FirstPartyProfile.CompatibilityFallback {
		t.Fatalf("fresh completed profile with InstalledUIHost=true should set compatibility_fallback=false: %+v", gotStrictNoThreads.FirstPartyProfile)
	}
	if gotStrictNoThreads.DesktopDefaultRoute != nil {
		t.Fatalf("desktop_default_route must omit when ThreadsUIAvailable returns false: %v", *gotStrictNoThreads.DesktopDefaultRoute)
	}

	// 3. Fresh Full: all 21 plugins selected, no desktop_default_route override.
	fullChoices := make(map[string]any, len(canonicalFirstPartySlugs))
	for _, slug := range canonicalFirstPartySlugs {
		fullChoices[slug] = true
	}
	settings.values[FirstPartyDistributionKey] = map[string]any{
		"profile_existed": false,
		"seed_complete":   true,
		"default_route":   "",
		"choices":         fullChoices,
	}
	gotFull, err := s.Meta(context.Background(), authHeaders)
	if err != nil {
		t.Fatal(err)
	}
	if gotFull.FirstPartyProfile == nil || len(gotFull.FirstPartyProfile.Choices) != len(canonicalFirstPartySlugs) || gotFull.DesktopDefaultRoute != nil {
		t.Fatalf("fresh Full projection mismatch: profile=%+v default=%v", gotFull.FirstPartyProfile, gotFull.DesktopDefaultRoute)
	}

	// 4. Upgraded existing profile: preserves explicit false disables, keeps
	// compatibility_fallback=true even with InstalledUIHost=true, never injects default_route.
	settings.values[FirstPartyDistributionKey] = map[string]any{
		"profile_existed": true,
		"seed_complete":   true,
		"default_route":   "threads",
		"choices":         map[string]any{"agents": true, "threads": true, "vault": false},
	}
	s.dependencies.ThreadsUIAvailable = func(context.Context) bool { return true }
	gotUpgrade, err := s.Meta(context.Background(), authHeaders)
	if err != nil {
		t.Fatal(err)
	}
	if gotUpgrade.FirstPartyProfile == nil || !gotUpgrade.FirstPartyProfile.CompatibilityFallback || gotUpgrade.FirstPartyProfile.Choices["vault"] {
		t.Fatalf("upgraded profile lost fallback or explicit disable: %+v", gotUpgrade.FirstPartyProfile)
	}
	if gotUpgrade.DesktopDefaultRoute != nil {
		t.Fatalf("upgraded profile must not receive fresh Basic default_route: %v", *gotUpgrade.DesktopDefaultRoute)
	}

	// 5. Unauthenticated post-onboarding caller must not receive first_party_profile or default route.
	gotAnon, err := s.Meta(context.Background(), http.Header{})
	if err != nil || gotAnon.FirstPartyProfile != nil || gotAnon.DesktopDefaultRoute != nil {
		t.Fatalf("anonymous caller received first-party metadata: %+v err=%v", gotAnon, err)
	}
}

func TestProjectFirstPartyInstalledUIHostGating(t *testing.T) {
	raw := map[string]any{
		"profile_existed": false,
		"seed_complete":   true,
		"default_route":   "threads",
		"choices": map[string]any{
			"agents":  true,
			"threads": true,
			"git":     false,
		},
	}
	if p := ProjectFirstPartyChoices(raw, false); p == nil || !p.CompatibilityFallback || p.Choices["git"] {
		t.Fatalf("expected compatibility fallback when installedUIHost=false, got %+v", p)
	}
	if p := ProjectFirstPartyChoices(raw, true); p == nil || p.CompatibilityFallback || !p.Choices["threads"] || p.Choices["git"] {
		t.Fatalf("expected strict installed mode when installedUIHost=true on fresh completed profile, got %+v", p)
	}
}

func TestMetaInstalledUIHostRouteReadiness(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		installed, threads, complete, fallback bool
		route                                  string
		calls                                  int
	}{
		{name: "compatibility skips package resolution", complete: true, fallback: true, route: "threads"},
		{name: "installed Threads available", installed: true, threads: true, complete: true, route: "threads", calls: 1},
		{name: "installed Threads unavailable", installed: true, complete: true, calls: 1},
		{name: "release seed still incomplete", installed: true, threads: true, fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, settings, _, _, _ := serviceFixture(1)
			settings.values[FirstPartyDistributionKey] = map[string]any{
				"profile_existed": false, "seed_complete": tc.complete, "default_route": "threads",
				"choices": map[string]any{"agents": true, "threads": true, "git": false},
			}
			calls := 0
			s.dependencies.InstalledUIHostCheck = func() bool { return tc.installed }
			s.dependencies.ThreadsUIAvailable = func(context.Context) bool {
				calls++
				return tc.threads
			}
			got, err := s.Meta(context.Background(), http.Header{"Authorization": []string{"Bearer full-account-token"}})
			if err != nil || got.FirstPartyProfile == nil || got.FirstPartyProfile.CompatibilityFallback != tc.fallback ||
				!got.FirstPartyProfile.Choices["threads"] || got.FirstPartyProfile.Choices["git"] {
				t.Fatalf("unexpected projected release profile: %+v err=%v", got.FirstPartyProfile, err)
			}
			if tc.route == "" {
				if got.DesktopDefaultRoute != nil {
					t.Fatalf("unexpected route %q", *got.DesktopDefaultRoute)
				}
			} else if got.DesktopDefaultRoute == nil || *got.DesktopDefaultRoute != tc.route {
				t.Fatalf("missing default route %q", tc.route)
			}
			if calls != tc.calls {
				t.Fatalf("Threads resolver called %d times, want %d", calls, tc.calls)
			}
		})
	}
}
