//go:build darwin && cgo && otto_installed_qualification

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"

	"otto/internal/desktop/app"
)

var qualificationLabel = regexp.MustCompile(`^com\.otto\.rewrite\.qual\.[0-9a-f]{32}$`)

// This hook is absent from ordinary release binaries. The coordinator owns the
// environment and private directory; no page input or default job is selected.
func installedQualification(plan *installedLaunchPlan, shell app.InstalledShell) (app.InstalledShell, error) {
	root, label := os.Getenv("OTTO_INSTALLED_QUAL_ROOT"), os.Getenv("OTTO_INSTALLED_QUAL_LABEL")
	port, portErr := strconv.Atoi(os.Getenv("OTTO_PORT"))
	if plan == nil || shell == nil || !filepath.IsAbs(root) || !qualificationLabel.MatchString(label) {
		return nil, errors.New("qualification requires explicit private root, unique label and concrete installed shell")
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm() != 0700 || owner.Uid != uint32(os.Getuid()) || plan.HostOptions.Home != root+"/home" || plan.HostOptions.DataDir != root+"/data" || plan.HostOptions.LogDir != root+"/logs" || portErr != nil || port < 1024 || port > 65535 || port == 17700 || port == 7700 || plan.HostOptions.APIOrigin != "http://127.0.0.1:"+strconv.Itoa(port) {
		return nil, errors.New("qualification must use its owned mode0700 root and isolated captured HOME/data/log/origin")
	}
	plan.HostOptions.Label = label
	return installedQualificationShell{actual: shell}, nil
}

type installedQualificationShell struct{ actual app.InstalledShell }

func (s installedQualificationShell) RunInstalled(ctx context.Context, boot app.InstalledBoot) error {
	if err := app.BindInstalledQualification(boot.Lifecycle); err != nil {
		return err
	}
	err := s.actual.RunInstalled(ctx, boot)
	return errors.Join(err, app.InstalledQualificationResult())
}
