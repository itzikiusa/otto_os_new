//go:build !darwin && !linux && !otto_git_plugin_only

package daemon

import (
	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitHunk(*spa.FirstPartyPluginUI, func(string) (string, bool)) gitservice.InstalledHunk {
	return nil
}
