package sessionmanager

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sandbox"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
)

func newUUID() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", failure(core.Internal, "generate provider session id: "+e.Error())
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func cloneCommand(s pty.CommandSpec) pty.CommandSpec {
	s.Args = append([]string{}, s.Args...)
	s.Env = append([][2]string{}, s.Env...)
	if s.CWD != nil {
		v := *s.CWD
		s.CWD = &v
	}
	return s
}
func metadata(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m
}
func boolField(m map[string]json.RawMessage, key string, want bool) bool {
	var value bool
	raw, ok := m[key]
	return ok && string(raw) != "null" && json.Unmarshal(raw, &value) == nil && value == want
}
func stringField(m map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(m[key], &value)
	return value
}
func (m *Manager) providerCommand(provider, sid, cwd string, resume bool, obj map[string]json.RawMessage) (pty.CommandSpec, error) {
	if m.providers == nil {
		return pty.CommandSpec{}, failure(core.Internal, "provider registry is not configured")
	}
	built, e := m.providers.BuildSpec(provider, sid, cwd, resume)
	if e != nil {
		return pty.CommandSpec{}, e
	}
	spec := pty.CommandSpec{Program: built.Program, Args: built.Args, CWD: built.Cwd, Env: built.Env}
	if provider != "shell" {
		var dirs []json.RawMessage
		if json.Unmarshal(obj["extra_dirs"], &dirs) == nil {
			for _, raw := range dirs {
				var dir string
				if json.Unmarshal(raw, &dir) == nil && dir != "" {
					spec.Args = append(spec.Args, "--add-dir", dir)
				}
			}
		}
	}
	if model := strings.TrimSpace(stringField(obj, "model")); model != "" {
		for _, arg := range m.providers.ModelArgsTemplate(provider) {
			spec.Args = append(spec.Args, strings.ReplaceAll(arg, "{model}", model))
		}
	}
	if provider == "claude" && boolField(obj, "lean_turn", true) {
		spec.Args = append(spec.Args, "--strict-mcp-config", "--disallowed-tools", "Bash Edit Write NotebookEdit WebFetch WebSearch Task")
	}
	if boolField(obj, "read_only", true) {
		untrusted := boolField(obj, "project_settings", false)
		if provider == "codex" {
			kept := spec.Args[:0]
			for _, arg := range spec.Args {
				if arg != "--search" {
					kept = append(kept, arg)
				}
			}
			spec.Args = kept
			if untrusted {
				spec.Args = append(spec.Args, "-c", "project_doc_max_bytes=0")
			}
		}
		if provider == "claude" {
			denied := []string{"Bash", "NotebookEdit"}
			if !boolField(obj, "allow_subagents", true) {
				denied = append(denied, "Task")
			}
			if untrusted {
				denied = append(denied, "WebFetch", "WebSearch")
			}
			spec.Args = append(spec.Args, "--disallowed-tools", strings.Join(denied, " "))
			if untrusted {
				spec.Args = append(spec.Args, "--setting-sources", "user", "--strict-mcp-config")
			}
		}
	}
	return spec, nil
}

// This cwd boundary applies to agents before any native trust or child spawn.
func (m *Manager) checkLaunchPolicies(ctx context.Context, kind sessionmodel.Kind, ws workspaces.Workspace, cwd string, obj map[string]json.RawMessage) error {
	if kind != sessionmodel.Agent {
		return nil
	}
	if root, e := m.vaultRoot(ctx, ws.ID, cwd); e != nil {
		return e
	} else if root != "" {
		return nil
	}
	if m.refinementRoot(ctx, ws.ID, cwd) != "" {
		return nil
	}
	unconfined := !boolField(obj, "read_only", true) && !m.processSandboxEnabled(ctx)
	return m.checkSessionCWD(ws, cwd, unconfined)
}
func (m *Manager) ensureAgentTrust(row sessionmodel.Session, account *launchAccount) {
	if account == nil && !m.options.Isolated {
		m.mu.Lock()
		if m.trust == nil || m.trust.home != m.options.Home {
			m.trust = NewTrustStore(m.options.Home)
		}
		trust := m.trust
		m.mu.Unlock()
		if e := trust.Ensure(row.Provider, row.CWD); e != nil {
			slog.Warn("could not pre-trust folder", "provider", row.Provider, "cwd", row.CWD, "error", e)
		}
	}
}
func (m *Manager) prepareAgent(ctx context.Context, spec *pty.CommandSpec, row sessionmodel.Session, ws workspaces.Workspace, account *launchAccount) error {
	m.ensureAgentTrust(row, account)
	if e := m.prepareMCP(ctx, spec, row); e != nil {
		return e
	}
	if e := m.provision(ctx, ws, row, spec, account); e != nil {
		return e
	}
	return m.injectAgentEnv(spec, row)
}
func (m *Manager) injectAgentEnv(spec *pty.CommandSpec, row sessionmodel.Session) error {
	if m.options.Home != "" {
		spec.Env = append(spec.Env, [2]string{"HOME", m.options.Home})
	}
	token, e := m.MintIngestToken(row.ID)
	if e != nil {
		return e
	}
	spec.Env = append(spec.Env, [2]string{"OTTO_INGEST_BASE", m.options.IngestBase}, [2]string{"OTTO_SESSION_ID", row.ID}, [2]string{"OTTO_INGEST_TOKEN", token})
	return nil
}
func (m *Manager) MintIngestToken(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if token, ok := m.ingestTokens[id]; ok {
		return token, nil
	}
	uuid, e := newUUID()
	if e != nil {
		return "", e
	}
	token := strings.ReplaceAll(uuid, "-", "")
	m.ingestTokens[id] = token
	return token, nil
}
func (m *Manager) VerifyIngestToken(id, token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	expected, ok := m.ingestTokens[id]
	return ok && subtle.ConstantTimeCompare([]byte(expected), []byte(token)) == 1
}
func pathWithin(path, base string) bool {
	components := func(p string) []string {
		out := []string{}
		if strings.HasPrefix(p, "/") {
			out = append(out, "/")
		}
		for _, part := range strings.Split(p, "/") {
			if part != "" && part != "." {
				out = append(out, part)
			}
		}
		return out
	}
	p, b := components(path), components(base)
	if len(b) > len(p) {
		return false
	}
	for i := range b {
		if p[i] != b[i] {
			return false
		}
	}
	return true
}

// CheckConfinedAgentCWD applies the existing human agent directory policy
// before a confined structured runtime prepares its own provider launch.
func (m *Manager) CheckConfinedAgentCWD(workspaceRoot, cwd string) error {
	return m.checkSessionCWD(workspaces.Workspace{RootPath: workspaceRoot}, cwd, false)
}

func (m *Manager) checkSessionCWD(ws workspaces.Workspace, cwd string, unconfined bool) error {
	why := sandbox.UnsafeSessionCWD(cwd, m.options.Home, m.sandboxDataDir())
	if why == nil {
		return nil
	}
	reason := *why
	home := m.options.Home
	real, e := filepath.EvalSymlinks(cwd)
	homeReal, he := filepath.EvalSymlinks(home)
	wsReal, we := filepath.EvalSymlinks(ws.RootPath)
	isHome := home != "" && e == nil && he == nil && real == homeReal
	if isHome && ((we == nil && real == wsReal) || unconfined) {
		return nil
	}
	return failure(core.Invalid, fmt.Sprintf("refusing to start an agent session in %s: it is %s", cwd, reason))
}
