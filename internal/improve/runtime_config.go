package improve

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type UpdateConfigRequest struct {
	Enabled        bool     `json:"enabled"`
	CadenceMinutes uint32   `json:"cadence_minutes"`
	LookbackHours  uint32   `json:"lookback_hours"`
	SkillAllowlist []string `json:"skill_allowlist"`
	Autonomy       Autonomy `json:"autonomy"`
	Providers      []string `json:"providers"`
	LiveEvolve     bool     `json:"live_evolve"`
}

var updateConfigSchema = serdejson.Schema{Name: "UpdateSelfImprovementReq", Fields: []serdejson.Field{
	{Name: "enabled", Kind: serdejson.Bool, Required: true}, {Name: "cadence_minutes", Kind: serdejson.Uint32, Required: true}, {Name: "lookback_hours", Kind: serdejson.Uint32, Required: true},
	{Name: "skill_allowlist", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Required: true}, {Name: "autonomy", Kind: serdejson.Enum, Variants: []string{"tiered", "propose", "auto"}, Required: true},
	{Name: "providers", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true}, {Name: "live_evolve", Kind: serdejson.Bool, Default: true},
}}

func (e *Engine) GetConfig(ctx context.Context, workspace string) (Config, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return Config{}, err
	}
	defer done()
	ws, err := e.workspaces.Get(ctx, workspace)
	if err != nil {
		return Config{}, err
	}
	return cfgForWorkspace(ws), nil
}
func (e *Engine) UpdateConfig(ctx context.Context, workspace string, req UpdateConfigRequest) (Config, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return Config{}, err
	}
	defer done()
	var cfg Config
	var callbackErr error
	_, err = e.workspaces.EditSettingsOrdered(ctx, workspace, func(settings *any) any {
		raw, err := orderedjson.Marshal(*settings)
		if err != nil {
			callbackErr = err
			return nil
		}
		cfg = EffectiveConfig(raw)
		reschedule := cfg.Enabled != req.Enabled || cfg.CadenceMinutes != req.CadenceMinutes
		cfg.Enabled = req.Enabled
		cfg.CadenceMinutes = req.CadenceMinutes
		cfg.LookbackHours = req.LookbackHours
		cfg.SkillAllowlist = append([]string{}, req.SkillAllowlist...)
		cfg.Autonomy = req.Autonomy
		cfg.Providers = append([]string{}, req.Providers...)
		if len(cfg.Providers) == 0 {
			cfg.Providers = []string{"claude"}
		}
		cfg.LiveEvolve = req.LiveEvolve
		if reschedule {
			anchor := chronotime.Now()
			if cfg.LastRunAt != nil {
				anchor = *cfg.LastRunAt
			}
			next, err := NextRun(cfg, anchor)
			if err != nil {
				callbackErr = err
				return nil
			}
			cfg.NextRunAt = &next
		}
		value, err := writeConfigValue(*settings, cfg)
		if err != nil {
			callbackErr = err
			return nil
		}
		*settings = value
		return nil
	})
	if err != nil {
		return Config{}, err
	}
	if callbackErr != nil {
		return Config{}, callbackErr
	}
	return cfg, nil
}
