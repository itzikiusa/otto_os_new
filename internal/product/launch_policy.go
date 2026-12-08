package product

import (
	"fmt"
	"otto/internal/keyedlocks"
	"strings"
)

const MaxAnalysisAgents = 12
const MaxProvidersPerAnalysisAgent = 4

var analysisStartLocks keyedlocks.Locks[string]

type AnalyzeAgentRequest struct {
	Skill     string   `json:"skill"`
	Name      *string  `json:"name"`
	Providers []string `json:"providers"`
	Model     *string  `json:"model"`
}

func ValidateAnalysisFanout(agents []AnalyzeAgentRequest) error {
	total := 0
	for _, a := range agents {
		n := 0
		for _, p := range a.Providers {
			if strings.TrimSpace(p) != "" {
				n++
			}
		}
		if n > MaxProvidersPerAnalysisAgent {
			return invalid(fmt.Sprintf("at most %d providers per analysis agent", MaxProvidersPerAnalysisAgent))
		}
		if n == 0 {
			n = 1
		}
		total += n
	}
	if total > MaxAnalysisAgents {
		return invalid(fmt.Sprintf("at most %d analysis agents (lenses × providers) per run", MaxAnalysisAgents))
	}
	return nil
}

// AnalysisSpecs preserves source asymmetries: an explicitly nonempty all-blank
// provider list produces zero specs, while an empty list defaults. Nonblank
// explicit provider names retain their whitespace and duplicates.
func AnalysisSpecs(agents []AnalyzeAgentRequest, defaultProvider string) []AgentSpec {
	if len(agents) == 0 {
		return []AgentSpec{{Name: "PO Overview", Skill: "po-story-overview", Provider: defaultProvider}, {Name: "Architecture", Skill: "story-architecture-overview", Provider: defaultProvider}, {Name: "Clarifying Questions", Skill: "story-clarifying-questions", Provider: defaultProvider}}
	}
	specs := []AgentSpec{}
	for _, a := range agents {
		name := a.Skill
		if a.Name != nil {
			name = *a.Name
		}
		providers := a.Providers
		if len(providers) == 0 {
			providers = []string{defaultProvider}
		}
		for _, provider := range providers {
			if strings.TrimSpace(provider) != "" {
				specs = append(specs, AgentSpec{Name: name, Skill: a.Skill, Provider: provider, Model: copyPublicationString(a.Model)})
			}
		}
	}
	return specs
}

// PlanProviders is source plan generation's separate trimming/default policy;
// it intentionally does not deduplicate repeated planning providers.
func PlanProviders(raw []string, provider, summarizer *string, defaultProvider string) ([]string, string) {
	providers := []string{}
	for _, p := range raw {
		if p = strings.TrimSpace(p); p != "" {
			providers = append(providers, p)
		}
	}
	if len(providers) == 0 {
		p := defaultProvider
		if provider != nil && strings.TrimSpace(*provider) != "" {
			p = strings.TrimSpace(*provider)
		}
		providers = []string{p}
	}
	summary := defaultProvider
	if summarizer != nil && strings.TrimSpace(*summarizer) != "" {
		summary = strings.TrimSpace(*summarizer)
	}
	return providers, summary
}
