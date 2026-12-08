package sessionmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
)

type Settings interface {
	Get(context.Context, string) (json.RawMessage, error)
}
type Options struct {
	Repo                 *sessionsrepo.Repo
	Auth                 *auth.Repo
	Settings             Settings
	Servers              ServerSource
	Launchers            *Launchers
	ToolsBinary, BaseURL string
	Logger               *slog.Logger
}

// Injection is per-process launch material. Env carries credentials and must
// never be persisted in session metadata or diagnostic command-line logging.
type Injection struct {
	Args []string
	Env  [][2]string
}

// Service borrows state/auth authority. Its token index records row IDs only;
// auth.Repo remains the sole durable authority. Close joins admitted work but
// does not revoke held processes' credentials during a daemon handoff.
type Service struct {
	ctx     context.Context
	cancel  context.CancelFunc
	options Options
	mu      sync.Mutex
	closed  bool
	workers sync.WaitGroup
	tokens  map[string]string
}

func New(parent context.Context, o Options) (*Service, error) {
	if parent == nil || o.Repo == nil {
		return nil, errors.New("session MCP requires daemon lifetime and actual session repository")
	}
	if o.Launchers == nil {
		o.Launchers = NewLaunchers(LauncherOptions{})
	}
	if o.ToolsBinary == "" {
		o.ToolsBinary = "ottod"
		if p, e := o.Launchers.exe(); e == nil && utf8.ValidString(p) {
			o.ToolsBinary = p
		}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(parent)
	return &Service{ctx: ctx, cancel: cancel, options: o, tokens: map[string]string{}}, nil
}
func (s *Service) Launchers() *Launchers { return s.options.Launchers }
func (s *Service) admit(caller context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "session MCP service is closed"}
	}
	if e := s.ctx.Err(); e != nil {
		s.mu.Unlock()
		return nil, nil, e
	}
	s.workers.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(caller)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel(); s.workers.Done() }, nil
}
func (s *Service) Close() { s.mu.Lock(); s.closed = true; s.mu.Unlock(); s.cancel(); s.workers.Wait() }
func (s *Service) warn(message string, e error) {
	if e != nil {
		s.options.Logger.Warn(message, "error", e)
	}
}
func (s *Service) credsPath(id string) string {
	return filepath.Join(s.options.Launchers.temp, "otto-mcp", id+".json")
}
func (s *Service) serverEnvPath(id, name string) string {
	return filepath.Join(s.options.Launchers.temp, "otto-mcp", id+"."+name+".env")
}
func (s *Service) removeServerEnvFiles(id string) {
	dir := filepath.Join(s.options.Launchers.temp, "otto-mcp")
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		n := entry.Name()
		if strings.HasPrefix(n, id+".") && strings.HasSuffix(n, ".env") {
			_ = removeFile(filepath.Join(dir, n))
		}
	}
}

// Cleanup removes per-process files before durable revocation. A durable
// failure preserves the row-ID index and prevents a later rotation from minting
// another credential without first revoking the old session ownership.
func (s *Service) Cleanup(caller context.Context, owner, id string) error {
	ctx, done, e := s.admitCleanup(caller)
	if e != nil {
		return e
	}
	defer done()
	return s.cleanup(ctx, owner, id)
}
func (s *Service) cleanup(ctx context.Context, owner, id string) error {
	_ = removeFile(s.credsPath(id))
	s.removeServerEnvFiles(id)
	authority := s.options.Auth
	if authority != nil {
		if _, e := authority.RevokeSessionTokens(ctx, owner, id); e != nil {
			return e
		}
	}
	s.mu.Lock()
	tokenID, ok := s.tokens[id]
	delete(s.tokens, id)
	s.mu.Unlock()
	if ok && authority != nil {
		_, apiErr := authority.RevokeAPIToken(ctx, owner, tokenID)
		s.warn("otto MCP tools: revoke token failed", apiErr)
		_, reviewerErr := authority.RevokeVaultReviewerToken(ctx, owner, tokenID)
		s.warn("otto reviewer MCP token: revoke failed", reviewerErr)
	}
	return nil
}
func metaFields(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m
}
func metaString(raw json.RawMessage, key string) *string {
	v := metaFields(raw)[key]
	if len(v) == 0 || v[0] != '"' {
		return nil
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return nil
	}
	return &s
}
func browserEnabled(raw json.RawMessage) bool {
	var b bool
	_ = json.Unmarshal(metaFields(raw)["browser"], &b)
	return b
}

// SessionMCPProfiles matches Rust's filter/map without deduplicating profiles.
func SessionMCPProfiles(raw json.RawMessage) string {
	var ids []json.RawMessage
	_ = json.Unmarshal(metaFields(raw)["mcp_profiles"], &ids)
	out := []string{}
	for _, v := range ids {
		var text string
		if len(v) == 0 || v[0] != '"' || json.Unmarshal(v, &text) != nil {
			continue
		}
		text = strings.TrimSpace(text)
		if text != "" && !strings.Contains(text, ",") {
			out = append(out, text)
		}
	}
	if len(out) == 0 {
		return "default"
	}
	return strings.Join(out, ",")
}
func toolsEnv(row sessionmodel.Session, token, base string) map[string]string {
	env := map[string]string{"OTTO_MCP_TOKEN": token, "OTTO_MCP_BASE": base, "OTTO_SESSION_ID": row.ID, "OTTO_WORKSPACE_ID": row.WorkspaceID, "OTTO_MCP_PROFILES": SessionMCPProfiles(row.Meta)}
	if source := metaString(row.Meta, "source"); source != nil {
		env["OTTO_SESSION_SOURCE"] = *source
	}
	return env
}
func envPairs(env map[string]string) [][2]string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, [2]string{k, env[k]})
	}
	return out
}
func (s *Service) maybeEnable(ctx context.Context, row sessionmodel.Session) (Injection, *ToolsServer) {
	empty := Injection{Args: []string{}, Env: [][2]string{}}
	if s.options.Settings == nil || s.options.Auth == nil {
		return empty, nil
	}
	v, settingErr := s.options.Settings.Get(ctx, settings.OttoMCPEnabledKey)
	if settingErr != nil {
		v = nil
	}
	if !settings.OttoMCPEnabledFor(v, row.WorkspaceID) {
		return empty, nil
	}
	if e := s.cleanup(ctx, row.CreatedBy, row.ID); e != nil {
		s.warn("otto MCP token rotation failed", e)
		return empty, nil
	}
	var token, tokenID string
	var e error
	if source := metaString(row.Meta, "source"); source != nil && *source == "vault-docs-review" {
		label := "otto-mcp:" + row.ID
		token, tokenID, e = s.options.Auth.IssueVaultReviewerToken(ctx, row.CreatedBy, &label, row.ID, row.WorkspaceID)
	} else {
		var info auth.APITokenInfo
		token, info, e = s.options.Auth.IssueSessionAPIToken(ctx, row.CreatedBy, row.ID)
		tokenID = info.ID
	}
	if e != nil {
		s.warn("otto MCP tools: mint token failed", e)
		return empty, nil
	}
	s.mu.Lock()
	s.tokens[row.ID] = tokenID
	s.mu.Unlock()
	env := toolsEnv(row, token, s.options.BaseURL)
	server := &ToolsServer{Command: s.options.ToolsBinary, Args: []string{"mcp-tools"}, Env: env}
	out := Injection{Args: []string{}, Env: envPairs(env)}
	if row.Provider == "grok" {
		s.warn("otto MCP tools: write .grok/config.toml failed", s.options.Launchers.EnableOttoToolsGrok(ctx, row.CWD, *server))
	}
	if row.Provider == "codex" {
		path := s.credsPath(row.ID)
		body, e := json.Marshal(map[string]any{"token": token, "base": s.options.BaseURL, "session_id": row.ID, "workspace_id": row.WorkspaceID, "source": metaString(row.Meta, "source"), "profiles": SessionMCPProfiles(row.Meta)})
		if e == nil {
			e = os.MkdirAll(filepath.Dir(path), 0700)
		}
		if e == nil {
			e = os.WriteFile(path, body, 0600)
		}
		if e == nil {
			e = os.Chmod(path, 0600)
		}
		if e == nil {
			out.Args = CodexMCPInjectArgs(s.options.ToolsBinary, path)
		} else {
			s.warn("otto MCP tools: write codex creds failed", e)
		}
	}
	return out, server
}
func canonicalCWD(path string) string {
	p, e := filepath.EvalSymlinks(path)
	if e != nil {
		return path
	}
	p, e = filepath.Abs(p)
	if e != nil {
		return path
	}
	return p
}

// Prepare is called while the manager holds ActivationGate's entry read lease.
// It must not reacquire that lease: a queued activation writer would deadlock a
// nested reader. Caller live IDs are a snapshot, with no manager locks retained.
// Source filesystem/auth failures remain best-effort; cancellation/lifetime
// failures are returned so no borrowed-state work outlives its owner.
func (s *Service) Prepare(caller context.Context, row sessionmodel.Session, liveIDs []string) (Injection, error) {
	ctx, done, e := s.admit(caller)
	if e != nil {
		return Injection{}, e
	}
	defer done()
	if e = ctx.Err(); e != nil {
		return Injection{}, e
	}
	out, server := s.maybeEnable(ctx, row)
	if e = ctx.Err(); e != nil {
		return out, e
	}
	users := []ServerSpec{}
	known := &users
	var lookupError *string
	if s.options.Servers != nil {
		users, e = s.options.Servers.EnabledServers(ctx, row.WorkspaceID)
		if e != nil {
			known = nil
			message := e.Error()
			lookupError = &message
			s.warn("enabled MCP servers unavailable; keeping previously managed user entries", e)
		} else {
			known = &users
		}
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	ownBrowser := browserEnabled(row.Meta)
	sharedBrowser := ownBrowser
	if !ownBrowser {
		ids := make([]string, 0, len(liveIDs))
		for _, id := range liveIDs {
			if id != row.ID {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			cwds, e := s.options.Repo.BrowserSessionCWDs(ctx, ids)
			if e != nil {
				s.warn("browser-session cwd lookup failed", e)
			} else {
				this := canonicalCWD(row.CWD)
				for _, cwd := range cwds {
					if canonicalCWD(cwd) == this {
						sharedBrowser = true
						break
					}
				}
			}
		}
	}
	cfg := ManagedConfig{Browser: sharedBrowser, UserServers: known, OttoTools: server}
	l := s.options.Launchers
	jsonNames, e := l.Reconcile(ctx, row.CWD, cfg)
	if e != nil {
		s.warn("reconcile workspace MCP config", e)
		jsonNames = []string{}
	}
	var agyNames []string
	if row.Provider == "agy" {
		agyNames, e = l.ReconcileAGY(ctx, row.CWD, cfg)
		if e != nil {
			s.warn("reconcile agy MCP config", e)
			agyNames = []string{}
		}
	}
	var grokError error
	if row.Provider == "grok" && known != nil {
		grokError = l.ReconcileUserServersGrok(ctx, row.CWD, *known)
		s.warn("reconcile grok MCP config", grokError)
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	codexOtto := len(out.Args) > 0
	delivered := []string{}
	switch row.Provider {
	case "agy":
		delivered = agyNames
	case "grok":
		if server != nil {
			delivered = append(delivered, OttoServer)
		}
		if known != nil && grokError == nil {
			for _, u := range *known {
				if !reserved(u.Name) {
					delivered = append(delivered, u.Name)
				}
			}
		}
	case "codex":
		if ownBrowser {
			out.Args = append(out.Args, l.CodexBrowserArgs()...)
			delivered = append(delivered, BrowserServer)
		}
		if codexOtto {
			delivered = append(delivered, OttoServer)
		}
		if known != nil {
			s.removeServerEnvFiles(row.ID)
			userOut := l.CodexUserServerArgs(*known, func(u ServerSpec) (string, error) {
				path := s.serverEnvPath(row.ID, u.Name)
				return path, writeEnv(path, u.Env)
			})
			out.Args = append(out.Args, userOut.Args...)
			delivered = append(delivered, userOut.Delivered...)
		}
	default:
		delivered = jsonNames
	}
	if delivered == nil {
		delivered = []string{}
	}
	var skipped []map[string]string
	if known != nil {
		skipped = SkippedServers(row.Provider, *known, delivered)
	}
	patch, _ := json.Marshal(map[string]any{"mcp_servers": delivered, "mcp_skipped": skipped, "mcp_servers_error": lookupError})
	s.warn("record MCP server snapshot", s.options.Repo.MergeMeta(ctx, row.ID, patch))
	if e = ctx.Err(); e != nil {
		return out, e
	}
	return out, nil
}
func SkippedServers(provider string, users []ServerSpec, delivered []string) []map[string]string {
	var out []map[string]string
	for _, u := range users {
		if reserved(u.Name) || contains(delivered, u.Name) {
			continue
		}
		keys := make([]string, 0, len(u.Env))
		for k := range u.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		bad := ""
		foundBad := false
		for _, k := range keys {
			if !shellName(k) {
				bad = k
				foundBad = true
				break
			}
		}
		reason := "Otto couldn’t write its launcher entry or private env file (see the daemon log)"
		if foundBad {
			reason = fmt.Sprintf("its env variable “%s” isn’t a valid shell variable name", bad)
		} else if provider == "codex" && !bareKey(u.Name) {
			reason = "Codex needs a name of letters, digits, ‘_’ and ‘-’, and no free one was left                  for this server"
		}
		out = append(out, map[string]string{"server": u.Name, "reason": reason})
	}
	return out
}
