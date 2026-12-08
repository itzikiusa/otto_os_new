package httpapi

import (
	"context"
	"encoding/json"

	"otto/internal/meta"
	"otto/internal/settings"
)

// defaultProvider retains the manager registry's disabled/unregistered-default
// filtering. Only explicit nonblank requests bypass that filter.
func (h *SQLHost) defaultProvider(ctx context.Context) string {
	repo := settings.New(h.store)
	raw, err := repo.Get(ctx, settings.DefaultProviderKey)
	if err != nil {
		return "claude"
	}
	var candidate string
	_ = json.Unmarshal(raw, &candidate)
	registry, err := meta.LoadRegistry(ctx, providerSettings{repo}, meta.Host{})
	if err != nil {
		return "claude"
	}
	return registry.ResolveDefault([]string{candidate})
}

type providerSettings struct{ repo *settings.SettingsRepo }

func (s providerSettings) Get(ctx context.Context, key string) (any, error) {
	raw, err := s.repo.Get(ctx, key)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	return value, nil
}
