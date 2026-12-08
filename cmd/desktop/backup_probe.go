//go:build otto_desktop_probe

package main

import (
	"otto/internal/daemon"
	"path/filepath"
)

func desktopBackupAdapters(dataDir string) *daemon.BackupAdapters {
	home := filepath.Join(dataDir, "probe-backup-home")
	return &daemon.BackupAdapters{GitBinary: filepath.Join(home, "never-execute-backup-git"), Environment: []string{"HOME=" + home, "PATH="}}
}
