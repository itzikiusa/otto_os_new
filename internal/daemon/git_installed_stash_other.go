//go:build !darwin && !linux && !otto_git_plugin_only

package daemon

import (
	"otto/internal/gitservice"
	"otto/internal/spa"
)

func installedGitStash(*spa.FirstPartyPluginUI, func(string) (string, bool)) gitservice.InstalledStash {
	return nil
}
