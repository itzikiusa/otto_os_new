//go:build !darwin && !linux && !otto_git_plugin_only

package daemon

import (
	"context"

	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitStatus(context.Context, *spa.FirstPartyPluginUI, func(string) (string, bool)) gitservice.InstalledStatusRead {
	return nil
}
