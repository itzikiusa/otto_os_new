//go:build otto_clickhouse_interop

package engineintegration

import (
	"context"
	"errors"
	"otto/internal/daemon"
	"otto/internal/k8s"
	"path/filepath"
)

type isolatedKubernetesExecutor struct{}

func (isolatedKubernetesExecutor) Execute(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
	return k8s.CLIOutput{}, errors.New("private engine fixture Kubernetes executor unavailable")
}
func isolatedKubernetesAdapters(home string) *daemon.KubernetesAdapters {
	path := filepath.Join(home, "no-kubernetes-binaries")
	return &daemon.KubernetesAdapters{Environment: []string{"HOME=" + home, "PATH=" + path}, Executor: isolatedKubernetesExecutor{}, Locator: &k8s.ToolLocator{Home: &home, Path: &path, SystemBins: []string{}}}
}
