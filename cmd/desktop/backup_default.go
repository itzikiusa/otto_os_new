//go:build otto_inproc_desktop && !otto_desktop_probe

package main

import "otto/internal/daemon"

func desktopBackupAdapters(string) *daemon.BackupAdapters { return nil }
