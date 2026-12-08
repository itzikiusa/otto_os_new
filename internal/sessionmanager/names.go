package sessionmanager

import (
	"context"
	"otto/internal/sessions/names"
)

func (m *Manager) allocateSessionName(ctx context.Context, workspace, user string) *names.Allocated {
	if m.options.NameThemes == nil {
		return nil
	}
	active, e := m.options.NameThemes.Active(ctx, user)
	theme := names.DefaultTheme
	if e == nil && active != nil {
		theme = *active
	}
	if theme == names.ThemeNone {
		return nil
	}
	titles, e := m.repo.OpenAgentTitles(ctx, workspace)
	if e != nil {
		return nil
	}
	used := make(map[string]struct{}, len(titles))
	// Preserve the source SQLite lower(title) projection verbatim. A second
	// Unicode case fold here would change the source's collision behavior.
	for _, title := range titles {
		used[title] = struct{}{}
	}
	if names.IsBuiltin(theme) {
		return names.AllocateBuiltin(theme, used)
	}
	custom, e := m.options.NameThemes.Get(ctx, theme)
	if e != nil {
		return names.AllocateBuiltin(names.DefaultTheme, used)
	}
	allocated := names.AllocateCustom(custom.Names, used)
	return &allocated
}
