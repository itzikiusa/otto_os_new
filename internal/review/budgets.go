package review

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	DefaultReviewerConcurrency     uint64 = 4
	SummarizerBudgetCapSeconds     uint64 = 1800
	OrchestratorBudgetCapSeconds   uint64 = 18000
	ChecksReviewerName                    = "Required checks"
	ReviewSpawnStaggerMilliseconds        = 1500
)

func ReviewerConcurrency(env *string) uint64 {
	if env == nil {
		return DefaultReviewerConcurrency
	}
	s := trim(*env)
	if strings.HasPrefix(s, "-") {
		return DefaultReviewerConcurrency
	}
	s = strings.TrimPrefix(s, "+")
	n, e := strconv.ParseUint(s, 10, 64)
	if e != nil || n == 0 {
		return DefaultReviewerConcurrency
	}
	return n
}
func ReviewAgentCancelKey(id string, index uint64) string { return fmt.Sprintf("%s:%d", id, index) }
func RepoReviewBindingKey(id string) string               { return "pr_review_repo:" + id }
func ModeSource(c Config) (Mode, string) {
	if c.Mode != nil {
		return *c.Mode, "stored config"
	}
	return FanOut, "default"
}
func ReviewAgentTimeoutSeconds(diffLen int, override *uint64) uint64 {
	if override != nil {
		return *override
	}
	switch {
	case diffLen < 4000:
		return 600
	case diffLen < 20000:
		return 1200
	case diffLen < 100000:
		return 1800
	case diffLen < 400000:
		return 3600
	default:
		return 7200
	}
}
func OrchestratorBudgetSeconds(base uint64, n int) uint64 {
	factor := uint64(1)
	if n > 0 {
		factor = uint64(n/2 + n%2)
	}
	if base >= OrchestratorBudgetCapSeconds || base > OrchestratorBudgetCapSeconds/factor {
		return OrchestratorBudgetCapSeconds
	}
	return base * factor
}
func ReviewWaitBudgetSeconds(c Config, diffLen int) (uint64, error) {
	a := ReviewAgentTimeoutSeconds(diffLen, c.TimeoutSeconds)
	m, _ := ModeSource(c)
	if m == Orchestrator {
		a = OrchestratorBudgetSeconds(a, len(c.Agents))
	}
	const extra = SummarizerBudgetCapSeconds + 600
	if a > math.MaxUint64-extra {
		return 0, fmt.Errorf("review wait duration overflow")
	}
	return a + extra, nil
}
func DefaultConfig(provider string) Config {
	return Config{Agents: []AgentConfig{{Name: "Correctness & bugs", Provider: provider, Providers: []string{provider}, Prompt: correctnessPrompt, Skill: "correctness-review"}, {Name: "Security & error handling", Provider: provider, Providers: []string{provider}, Prompt: securityPrompt, Skill: "security-review"}}, Summarizer: AgentConfig{Name: "Summarizer", Provider: "claude", Providers: []string{}, Prompt: summarizerPrompt}, CustomPresets: []AgentConfig{}}
}
