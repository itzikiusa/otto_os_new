package providerresolve

import (
	"context"
	"otto/internal/meta"
	"otto/internal/workspaces"
)

// ResolveDefaultIgnoringSettingsError matches workflow run_env's
// settings.get(...).await.ok().flatten(): an unreadable global preference is
// absent, while the workspace preference still participates in the actual
// enabled-provider registry. Other callers retain ResolveOrFallback semantics.
func (r *Resolver) ResolveDefaultIgnoringSettingsError(ctx context.Context, workspace *workspaces.Workspace) string {
	local := ""
	if workspace != nil {
		local = meta.WorkspaceDefault(workspace.Settings)
	}
	global, e := r.GlobalDefaultProvider(ctx)
	if e != nil {
		global = ""
	}
	return r.providers.ResolveDefault([]string{local, global})
}
