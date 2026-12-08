//go:build !otto_installed_qualification

package main

import "otto/internal/desktop/app"

// Normal builds retain the exact production label and concrete shell.
func installedQualification(plan *installedLaunchPlan, shell app.InstalledShell) (app.InstalledShell, error) {
	return shell, nil
}
