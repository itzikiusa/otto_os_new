//go:build !darwin && !linux && !otto_git_plugin_only

package daemon

import (
	"context"

	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitHistory(context.Context, *spa.FirstPartyPluginUI, func(string) (string, bool)) gitservice.InstalledHistoryRead {
	return nil
}
