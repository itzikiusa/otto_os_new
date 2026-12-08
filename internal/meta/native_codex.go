package meta

import (
	"fmt"
	"strings"

	"otto/internal/core"
)

// BuildNativeCodexSpec selects the same registered executable, but never sends
// interactive/resume/bypass templates to app-server. Unknown custom argv are
// refused rather than silently discarding a configured routing/security flag.
func (r *Registry) BuildNativeCodexSpec(cwd string) (CommandSpec, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.providers["codex"]
	if !ok {
		return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: "Codex provider is not configured"}
	}
	if _, disabled := r.disabled["codex"]; disabled {
		return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: "Codex provider is disabled"}
	}
	if !spec.CapturesSessionID && len(spec.Args) != 0 {
		return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: "native Codex does not accept custom interactive launch arguments; use PTY or configure a supported native executable"}
	}
	if spec.Cmd == "" || strings.Contains(spec.Cmd, "{sid}") {
		return CommandSpec{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unsupported native Codex executable %q", spec.Cmd)}
	}
	program := strings.ReplaceAll(spec.Cmd, "{cwd}", cwd)
	return CommandSpec{Program: program, Args: []string{"app-server", "--listen", "stdio://"}, Cwd: &cwd, Env: [][2]string{}}, nil
}
