//go:build otto_desktop_probe

package main

import (
	"context"
	"errors"
	"otto/internal/daemon"
	"otto/internal/k8s"
	"path/filepath"
)

type isolatedKubernetesExecutor struct{}

func (isolatedKubernetesExecutor) Execute(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
	return k8s.CLIOutput{}, errors.New("private desktop probe Kubernetes executor unavailable")
}
func desktopKubernetesAdapters(dataDir string) *daemon.KubernetesAdapters {
	home, path := filepath.Join(dataDir, "probe-k8s-home"), filepath.Join(dataDir, "probe-k8s-empty-bin")
	return &daemon.KubernetesAdapters{Environment: []string{"HOME=" + home, "PATH=" + path}, Executor: isolatedKubernetesExecutor{}, Locator: &k8s.ToolLocator{Home: &home, Path: &path, SystemBins: []string{}}}
}
