package budget

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"

	"otto/internal/core"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/usage/reportmodel"
	"otto/internal/workspaces"
)

const SettingsKey = "usage_budgets"

type TotalsReader interface {
	SessionTotals(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error)
	SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error)
	SessionTotalsBackground(context.Context, uint32, bool) ([]reportmodel.SessionTotals, bool)
}
type Service struct {
	store      *state.Store
	settings   *settings.SettingsRepo
	workspaces *workspaces.Repo
	totals     TotalsReader
	logger     *slog.Logger
}

func New(store *state.Store, totals TotalsReader) (*Service, error) {
	if store == nil || totals == nil {
		return nil, fmt.Errorf("budget service requires state and usage totals")
	}
	v := reflect.ValueOf(totals)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if v.IsNil() {
			return nil, fmt.Errorf("budget service requires usage totals")
		}
	}
	return &Service{store: store, settings: settings.New(store), workspaces: workspaces.New(store), totals: totals, logger: slog.Default()}, nil
}
func (s *Service) ReadConfig(ctx context.Context) (*Config, error) {
	raw, e := s.settings.Get(ctx, SettingsKey)
	if e != nil {
		return nil, e
	}
	if raw == nil {
		return nil, nil
	}
	c, e := decodeStored(raw)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "stored usage budgets don't parse: " + e.Error()}
	}
	return &c, nil
}
func (s *Service) StoredConfig(ctx context.Context) *Config {
	c, e := s.ReadConfig(ctx)
	if e != nil {
		s.logger.Warn("usage budgets unreadable", "error", e)
		return nil
	}
	return c
}
func (s *Service) TryConfig(ctx context.Context) (Config, error) {
	c, e := s.ReadConfig(ctx)
	if e != nil {
		return Config{}, e
	}
	if c == nil {
		return Config{}, nil
	}
	return *c, nil
}
func (s *Service) Config(ctx context.Context) Config {
	c, e := s.TryConfig(ctx)
	if e != nil {
		s.logger.Warn("usage budgets unreadable; sampler skips this tick", "error", e)
		return Config{}
	}
	return c
}
func (s *Service) SaveConfig(ctx context.Context, c Config) error {
	raw, e := c.CanonicalJSON()
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "serialize budgets: " + e.Error()}
	}
	return s.settings.Put(ctx, SettingsKey, raw)
}
func (s *Service) fold(ctx context.Context, c Config, totals []reportmodel.SessionTotals) Status {
	out := rows(c, totals)
	for i := range out {
		if out[i].Scope == "workspace" {
			if w, e := s.workspaces.Get(ctx, out[i].Key); e == nil {
				label := w.Name
				out[i].Label = &label
			}
		}
	}
	return Status{Config: c, WindowDays: c.WindowDays, Rows: out}
}
func (s *Service) Status(ctx context.Context, c Config) Status {
	c.WindowDays = BudgetWindow(c)
	totals, e := s.totals.SessionTotals(ctx, c.WindowDays, true)
	if e != nil {
		s.logger.Warn("budget status: spend unavailable", "error", e)
		out := s.fold(ctx, c, nil)
		out.SpendUnavailable = true
		return out
	}
	return s.fold(ctx, c, totals)
}
func (s *Service) StatusBackground(ctx context.Context, c Config) (Status, bool) {
	c.WindowDays = BudgetWindow(c)
	totals, ok := s.totals.SessionTotalsBackground(ctx, c.WindowDays, true)
	if !ok {
		return Status{}, false
	}
	return s.fold(ctx, c, totals), true
}
func (s *Service) CheckBudget(ctx context.Context, workspace, provider string) Verdict {
	c, e := s.TryConfig(ctx)
	if e != nil {
		s.logger.Warn("budget config unavailable", "error", e, "workspace_id", workspace, "provider", provider)
		reason := "Budget settings unavailable; fix or re-save them under Usage → Budgets and retry"
		return Verdict{true, false, &reason}
	}
	if !c.Enforce {
		return Verdict{}
	}
	relevant := false
	for _, b := range c.Workspaces {
		if b.WorkspaceID == workspace && b.MonthlyUSD > 0 {
			relevant = true
			break
		}
	}
	if !relevant {
		for _, b := range c.Providers {
			if b.Provider == provider && b.MonthlyUSD > 0 {
				relevant = true
				break
			}
		}
	}
	if !relevant {
		return Verdict{}
	}
	c.WindowDays = BudgetWindow(c)
	totals, e := s.totals.SessionTotalsForBudget(ctx, c.WindowDays, true)
	if e != nil {
		s.logger.Warn("budget spend unavailable", "error", e, "workspace_id", workspace, "provider", provider)
		reason := "Budget spend unavailable; retry after usage accounting recovers"
		return Verdict{c.BlockOnExceed, false, &reason}
	}
	return verdictFrom(c, totals, workspace, provider)
}
