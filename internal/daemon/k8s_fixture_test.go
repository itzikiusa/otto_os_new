package daemon

import (
	"context"
	"errors"
	"otto/internal/k8s"
	"testing"
)

type privateKubernetesExecutor struct{}

func (privateKubernetesExecutor) Execute(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
	return k8s.CLIOutput{}, errors.New("private fixture Kubernetes executor unavailable")
}
func privateKubernetesAdapters(t *testing.T, selectedHome func() (string, bool)) *KubernetesAdapters {
	t.Helper()
	home, ok := selectedHome()
	if !ok || home == "" {
		t.Fatal("private Kubernetes fixture requires captured HOME")
	}
	emptyPath := t.TempDir()
	return &KubernetesAdapters{Environment: []string{"HOME=" + home, "PATH=" + emptyPath}, Executor: privateKubernetesExecutor{}, Locator: &k8s.ToolLocator{Home: &home, Path: &emptyPath, SystemBins: []string{}}}
}
