package usage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"otto/internal/settings"
	"otto/internal/usage/managedartifact"
)

const managedSelectionKey = "usage_managed_selection"

// AnalyticsSelection binds one runtime to its independently owned analytics
// clone. It is private state, not an additional public usage Config field.
type AnalyticsSelection struct {
	Binary          string                          `json:"binary"`
	DataDir         string                          `json:"data_dir"`
	RuntimeIdentity managedartifact.RuntimeIdentity `json:"runtime_identity"`
}
type ManagedState interface {
	Load(context.Context) (AnalyticsSelection, error)
	Commit(context.Context, Config, AnalyticsSelection) error
}
type settingsManagedState struct{ repo *settings.SettingsRepo }

func NewSettingsManagedState(repo *settings.SettingsRepo) ManagedState {
	return settingsManagedState{repo: repo}
}
func (s settingsManagedState) Load(ctx context.Context) (AnalyticsSelection, error) {
	if s.repo == nil {
		return AnalyticsSelection{}, errors.New("managed usage settings repository is required")
	}
	raw, err := s.repo.Get(ctx, managedSelectionKey)
	if err != nil {
		return AnalyticsSelection{}, err
	}
	if len(raw) == 0 {
		return AnalyticsSelection{}, nil
	}
	var selection AnalyticsSelection
	if err = json.Unmarshal(raw, &selection); err != nil {
		return AnalyticsSelection{}, err
	}
	if err = validateAnalyticsSelection(selection); err != nil {
		return AnalyticsSelection{}, err
	}
	return selection, nil
}
func validateAnalyticsSelection(selection AnalyticsSelection) error {
	if !filepath.IsAbs(selection.Binary) || !filepath.IsAbs(selection.DataDir) || filepath.Clean(selection.Binary) != selection.Binary || filepath.Clean(selection.DataDir) != selection.DataDir {
		return errors.New("managed analytics selection requires absolute clean runtime/data paths")
	}
	return nil
}
func (s settingsManagedState) Commit(ctx context.Context, config Config, selection AnalyticsSelection) error {
	if s.repo == nil {
		return errors.New("managed usage settings repository is required")
	}
	if err := validateAnalyticsSelection(selection); err != nil {
		return err
	}
	if config.ClickHousePath == nil || *config.ClickHousePath != selection.Binary {
		return errors.New("managed usage config/runtime selection mismatch")
	}
	encodedConfig, err := json.Marshal(config)
	if err != nil {
		return err
	}
	encodedSelection, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	// Both keys update in ONE SQLite transaction. A binding failure cannot leave
	// config pointing at a new runtime with the old analytics data directory.
	return s.repo.PutMany(ctx, map[string]json.RawMessage{"usage": encodedConfig, managedSelectionKey: encodedSelection})
}
