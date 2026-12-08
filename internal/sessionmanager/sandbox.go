package sessionmanager

import (
	"context"
	"os"
	"path/filepath"

	"otto/internal/pty"
	"otto/internal/sandbox"
	"otto/internal/sessionmodel"
)

func (m *Manager) sandboxDataDir() string {
	if m.options.DataDir != "" {
		return m.options.DataDir
	}
	if value := os.Getenv("OTTO_DATA_DIR"); value != "" {
		return value
	}
	return filepath.Join(m.options.Home, "Library/Application Support/Otto")
}

// This strict error default is used only to relax the cwd boundary. The
// optional runtime's separate read failure remains source best-effort below.
func (m *Manager) processSandboxEnabled(ctx context.Context) bool {
	if !sandbox.IsSupported() || m.options.Settings == nil {
		return false
	}
	cfg, e := m.options.Settings.Get(ctx, "process_sandbox")
	if e != nil {
		return true
	}
	object, _ := cfg.(map[string]any)
	return object["enabled"] == true
}
func (m *Manager) sandboxNetwork(ctx context.Context, row sessionmodel.Session) *sandbox.NetworkPolicy {
	if row.Kind != sessionmodel.Agent || row.CWD == "" {
		return nil
	}
	if boolField(metadata(row.Meta), "read_only", true) {
		network := sandbox.Full
		return &network
	}
	if m.options.Settings == nil {
		return nil
	}
	cfg, e := m.options.Settings.Get(ctx, "process_sandbox")
	if e != nil {
		return nil
	}
	object, _ := cfg.(map[string]any)
	return sandbox.Decision(object, string(row.Kind), row.Provider)
}
func (m *Manager) sandboxPolicy(ctx context.Context, cwd string, network sandbox.NetworkPolicy, readOnly bool, extraRoots ...string) sandbox.Policy {
	extra := append([]string{}, extraRoots...)
	if common := m.resolveGitCommonDir(ctx, cwd); common != "" {
		extra = append(extra, common)
	}
	policy := sandbox.ForAgent(cwd, m.options.Home, m.sandboxDataDir(), extra, network)
	if readOnly {
		policy = policy.HardenReadOnly(cwd, m.options.Home)
	}
	return policy
}

// ProcessSandboxPolicy is the source non-PTY task seam. It never launches the
// sandbox; the process owner applies Wrap to its fully injected command.
func (m *Manager) ProcessSandboxPolicy(ctx context.Context, provider, cwd string) *sandbox.Policy {
	if !sandbox.IsSupported() || m.options.Settings == nil {
		return nil
	}
	cfg, e := m.options.Settings.Get(ctx, "process_sandbox")
	if e != nil {
		return nil
	}
	object, _ := cfg.(map[string]any)
	network := sandbox.Decision(object, string(sessionmodel.Agent), provider)
	if network == nil {
		return nil
	}
	policy := m.sandboxPolicy(ctx, cwd, *network, false)
	return &policy
}
func (m *Manager) applySandbox(ctx context.Context, spec *pty.CommandSpec, row sessionmodel.Session) {
	if !sandbox.IsSupported() {
		return
	}
	network := m.sandboxNetwork(ctx, row)
	if network == nil {
		return
	}
	extra := m.sandboxExtraRoots(ctx, row)
	policy := m.sandboxPolicy(ctx, row.CWD, *network, boolField(metadata(row.Meta), "read_only", true), extra...)
	for i := len(spec.Env) - 1; i >= 0; i-- {
		if spec.Env[i][0] == "CODEX_HOME" {
			shadow := spec.Env[i][1]
			if filepath.IsAbs(shadow) && !pathWithin(shadow, m.sandboxDataDir()) {
				policy = policy.AllowProviderHome(shadow)
			}
			break
		}
	}
	cache := filepath.Join(os.TempDir(), "otto-agent-cache", row.ID)
	sandbox.SeedAgentCache(cache, m.options.Home, os.LookupEnv)
	spec.Env = append(spec.Env, sandbox.AgentCacheEnv(cache)...)
	spec.Program, spec.Args = policy.Wrap(spec.Program, spec.Args)
}

// sandboxExtraRoots preserves existing scoped roots and adds only a still-valid
// typed Vault grant. It performs no native execution or trust writes.
func (m *Manager) sandboxExtraRoots(ctx context.Context, row sessionmodel.Session) []string {
	extra := []string{}
	if root := m.refinementRoot(ctx, row.WorkspaceID, row.CWD); root != "" {
		extra = append(extra, root)
	}
	if home := m.ProviderHome(row); home != nil {
		extra = append(extra, *home)
	}
	if root, e := m.vaultRoot(ctx, row.WorkspaceID, row.CWD); e == nil && root != "" {
		extra = append(extra, root)
	}
	return extra
}
