package skillevalcore

import "otto/internal/skillmodel"

func DefaultSkillEvalConfig(provider string) skillmodel.SkillEvalConfig {
	return skillmodel.SkillEvalConfig{Validations: []skillmodel.SkillEvalValidationCfg{
		{Name: "logging", Criteria: "Logging follows the skill's conventions: context-aware/structured logging is used, log levels are appropriate, and no sensitive data or noisy logs leak in.", Providers: []string{provider}},
		{Name: "documentation", Criteria: "Public functions/types and the feature are documented as the skill requires (doc comments, README/OpenAPI updates where applicable). Docs match the code.", Providers: []string{provider}},
		{Name: "properties-config", Criteria: "Any new properties/config/system-parameters the feature needs are actually added and wired in (not just referenced), following the skill's configuration patterns.", Providers: []string{provider}},
		{Name: "variable-naming", Criteria: "Variable and parameter names are clear, consistent, and follow the skill's and language's naming conventions; no cryptic or misleading names.", Providers: []string{provider}},
		{Name: "type-naming", Criteria: "Class/struct/receiver/interface names follow the skill's and language's conventions and accurately describe their responsibility.", Providers: []string{provider}},
	}, Improver: skillmodel.SkillEvalImproverCfg{Provider: provider}, Iterations: 2, ValidatorPasses: 1, Weights: skillmodel.DefaultScoreWeights(), PromoteMinScore: 80, RequireProofPass: true}
}
