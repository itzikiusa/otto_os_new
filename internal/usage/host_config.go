package usage

import (
	"context"
	"otto/internal/serdejson"
	"otto/internal/settings"
)

// LoadHostConfig preserves boot's distinction between an unreadable setting
// (startup error) and a readable incompatible value (whole source defaults).
func LoadHostConfig(ctx context.Context, repo *settings.SettingsRepo) (Config, error) {
	if repo == nil {
		return Config{}, internal("read usage setting: settings repository required", nil)
	}
	raw, err := repo.Get(ctx, "usage")
	if err != nil {
		return Config{}, internal("read usage setting: ", err)
	}
	if raw != nil {
		if _, err := serdejson.ParseValue(raw); err != nil {
			return Config{}, internal("read usage setting: ", err)
		}
	}
	return ConfigFromJSON(raw), nil
}
