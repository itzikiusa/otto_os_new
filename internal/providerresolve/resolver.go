// Package providerresolve implements the source daemon's shared provider
// selection over the real settings/workspace repositories and live registry.
package providerresolve

import (
	"context"
	"encoding/json"
	"log/slog"
	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
)

type Resolver struct {
	settings   *settings.SettingsRepo
	workspaces *workspaces.Repo
	providers  *meta.Registry
	logger     *slog.Logger
}

func New(store *state.Store, providers *meta.Registry) (*Resolver, error) {
	if store == nil || store.Reader == nil || store.Writer == nil || providers == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "provider resolution requires state and provider registry"}
	}
	return &Resolver{settings: settings.New(store), workspaces: workspaces.New(store), providers: providers, logger: slog.Default()}, nil
}

// GlobalDefaultProvider accepts a bare JSON string. Unset or differently shaped
// preferences mean no default; actual repository/JSON read failures propagate.
func (r *Resolver) GlobalDefaultProvider(ctx context.Context) (string, error) {
	raw, e := r.settings.Get(ctx, settings.DefaultProviderKey)
	if e != nil {
		return "", e
	}
	var value any
	if len(raw) > 0 {
		if e = json.Unmarshal(raw, &value); e != nil {
			return "", e
		}
	}
	return meta.GlobalDefault(value), nil
}
func (r *Resolver) Resolve(ctx context.Context, workspace *workspaces.Workspace, requested *string) (string, error) {
	if requested != nil {
		if value := strings.TrimSpace(*requested); value != "" {
			return value, nil
		}
	}
	workspaceDefault := ""
	if workspace != nil {
		workspaceDefault = meta.WorkspaceDefault(workspace.Settings)
	}
	global, e := r.GlobalDefaultProvider(ctx)
	if e != nil {
		return "", e
	}
	return r.providers.ResolveDefault([]string{workspaceDefault, global}), nil
}
func (r *Resolver) ResolveForWorkspace(ctx context.Context, workspaceID string, requested *string) (string, error) {
	if requested != nil {
		if value := strings.TrimSpace(*requested); value != "" {
			return value, nil
		}
	}
	workspace, e := r.workspaces.Get(ctx, workspaceID)
	if e != nil {
		return "", e
	}
	return r.Resolve(ctx, &workspace, nil)
}
func (r *Resolver) ResolveOrFallback(ctx context.Context, workspace *workspaces.Workspace, requested *string, site string) string {
	provider, e := r.Resolve(ctx, workspace, requested)
	if e == nil {
		return provider
	}
	r.logger.Warn("provider resolution failed; using fallback", "site", site, "error", e)
	return meta.FallbackProvider
}
