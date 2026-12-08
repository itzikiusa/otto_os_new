//go:build !otto_git_plugin_only

package daemon

import (
	"os"
	"path/filepath"
	"strings"

	"otto/internal/gitservice"
)

// optionalGitPlanNormalizerFromEnv enables the credential-free external Git
// plan normalizer only when explicitly configured via OTTO_GIT_PLAN_WORKER_BIN
// pointing to an existing regular executable. All git exec, credentials,
// transport, and internal daemon consumers remain strictly daemon-owned.
func optionalGitPlanNormalizerFromEnv() gitservice.GitPlanNormalizer {
	bin := strings.TrimSpace(os.Getenv("OTTO_GIT_PLAN_WORKER_BIN"))
	if bin == "" {
		return nil
	}
	clean := filepath.Clean(bin)
	info, err := os.Stat(clean)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil
	}
	return &gitservice.ProtocolGitPlanNormalizer{Command: []string{clean}}
}
