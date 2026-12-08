//go:build !darwin && !linux && !otto_git_plugin_only

package daemon

import (
	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitCommit(*spa.FirstPartyPluginUI, func(string) (string, bool)) gitservice.InstalledCommit {
	return nil
}
