package meta

import "context"

// FirstPartyDistributionKey matches crates/otto-state/src/settings.rs
// (`FIRST_PARTY_DISTRIBUTION_KEY`) so upgraded and fresh profiles share the
// exact existing settings row with zero SQL migration.
const FirstPartyDistributionKey = "first_party_distribution_v1"

// FirstPartyProfile mirrors crates/otto-core/src/api/auth.rs `FirstPartyProfile`
// and docs/contracts/api.md row #2 (`/api/v1/meta`).
type FirstPartyProfile struct {
	CompatibilityFallback bool            `json:"compatibility_fallback"`
	Choices               map[string]bool `json:"choices"`
}

// canonicalFirstPartySlugs matches crates/otto-plugin-assets/src/package.rs
// `FIRST_PARTY_PLUGIN_SLUGS` (all 21 first-party catalog plugins).
var canonicalFirstPartySlugs = [...]string{
	"agents",
	"api",
	"aws",
	"browser",
	"ci",
	"connectors",
	"containers",
	"git",
	"home",
	"ide",
	"insights",
	"kubernetes",
	"mcp",
	"personal-agents",
	"product",
	"rooms",
	"skills-lab",
	"threads",
	"usage",
	"vault",
	"workflows",
}

// CanonicalFirstPartySlugs returns a copy of the 21 canonical first-party
// catalog plugin slugs matching crates/otto-plugin-assets/src/package.rs
// (`FIRST_PARTY_PLUGIN_SLUGS`).
func CanonicalFirstPartySlugs() []string {
	out := make([]string, len(canonicalFirstPartySlugs))
	copy(out, canonicalFirstPartySlugs[:])
	return out
}

// ProjectFirstPartyChoices projects the durable `first_party_distribution_v1`
// settings object into the `/api/v1/meta` wire shape.
//
// When `installedUIHost` is false (the current Go asset host does not yet serve
// verified installed UI packages), `CompatibilityFallback` stays true so
// selected routes (`choice == true`) resolve via bundled chunks while explicit
// `false` disables (including unselected Basic plugins) remain unavailable in
// `firstPartyRoutePolicy`.
func ProjectFirstPartyChoices(raw any, installedUIHost bool) *FirstPartyProfile {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	rawChoices, ok := obj["choices"].(map[string]any)
	if !ok {
		return nil
	}
	profileExisted, okExisted := obj["profile_existed"].(bool)
	seedComplete, okComplete := obj["seed_complete"].(bool)
	if !okExisted || !okComplete {
		return nil
	}
	choices := make(map[string]bool, len(canonicalFirstPartySlugs))
	for _, slug := range canonicalFirstPartySlugs {
		if val, exists := rawChoices[slug]; exists {
			if b, isBool := val.(bool); isBool {
				choices[slug] = b
			}
		}
	}
	return &FirstPartyProfile{
		CompatibilityFallback: profileExisted || !seedComplete || !installedUIHost,
		Choices:               choices,
	}
}

// RequestsBasicDefault matches crates/otto-server/src/routes/meta.rs
// `requests_basic_default`: only a genuinely fresh, completed Basic profile
// with `threads` enabled requests the `"threads"` default route.
func RequestsBasicDefault(raw any) bool {
	obj, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	existed, okExisted := obj["profile_existed"].(bool)
	complete, okComplete := obj["seed_complete"].(bool)
	route, okRoute := obj["default_route"].(string)
	if !okExisted || existed || !okComplete || !complete || !okRoute || route != "threads" {
		return false
	}
	choices, ok := obj["choices"].(map[string]any)
	if !ok {
		return false
	}
	threadsEnabled, ok := choices["threads"].(bool)
	return ok && threadsEnabled
}

func (s *Service) projectFirstParty(ctx context.Context, needsOnboarding bool) (*FirstPartyProfile, *string) {
	if needsOnboarding || s.dependencies.Settings == nil {
		return nil, nil
	}
	raw, err := s.dependencies.Settings.Get(ctx, FirstPartyDistributionKey)
	if err != nil || raw == nil {
		return nil, nil
	}
	installedUIHost := s.dependencies.InstalledUIHost || (s.dependencies.InstalledUIHostCheck != nil && s.dependencies.InstalledUIHostCheck())
	profile := ProjectFirstPartyChoices(raw, installedUIHost)
	var defaultRoute *string
	if RequestsBasicDefault(raw) {
		threadsReady := !installedUIHost
		if installedUIHost && s.dependencies.ThreadsUIAvailable != nil {
			threadsReady = s.dependencies.ThreadsUIAvailable(ctx)
		}
		if threadsReady {
			route := "threads"
			defaultRoute = &route
		}
	}
	return profile, defaultRoute
}
