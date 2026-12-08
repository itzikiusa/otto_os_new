// Package budget preserves persisted usage caps and strict spend admission.
// It depends on reportmodel rather than its parent usage runtime.
package budget

import "encoding/json"

type WorkspaceBudget struct {
	WorkspaceID string  `json:"workspace_id"`
	MonthlyUSD  float64 `json:"monthly_usd"`
}
type ProviderBudget struct {
	Provider   string  `json:"provider"`
	MonthlyUSD float64 `json:"monthly_usd"`
}
type Config struct {
	Enforce       bool              `json:"enforce"`
	BlockOnExceed bool              `json:"block_on_exceed"`
	WindowDays    uint32            `json:"window_days"`
	Workspaces    []WorkspaceBudget `json:"workspaces"`
	Providers     []ProviderBudget  `json:"providers"`
}
type Row struct {
	Scope        string  `json:"scope"`
	Key          string  `json:"key"`
	Label        *string `json:"label"`
	LimitUSD     float64 `json:"limit_usd"`
	SpentUSD     float64 `json:"spent_usd"`
	UsedFraction float64 `json:"used_fraction"`
	Warning      bool    `json:"warning"`
	Exceeded     bool    `json:"exceeded"`
}
type Status struct {
	Config           Config `json:"config"`
	WindowDays       uint32 `json:"window_days"`
	Rows             []Row  `json:"rows"`
	SpendUnavailable bool   `json:"spend_unavailable"`
}
type Verdict struct {
	Blocked, Exceeded bool
	Reason            *string
}

func BudgetWindow(cfg Config) uint32 {
	if cfg.WindowDays == 0 {
		return 30
	}
	if cfg.WindowDays > 3650 {
		return 3650
	}
	return cfg.WindowDays
}
func (s Status) MarshalJSON() ([]byte, error) {
	type plain Status
	if s.Rows == nil {
		s.Rows = []Row{}
	}
	return json.Marshal(plain(s))
}
