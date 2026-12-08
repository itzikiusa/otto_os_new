package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/audit"
	"otto/internal/brokersrepo"
	"otto/internal/channelsrepo"
	"otto/internal/connectionsrepo"
	"otto/internal/issues"
	"otto/internal/lsp"
	"otto/internal/mcprepo"
	"otto/internal/meta"
	"otto/internal/redact"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type capabilityDep struct {
	Kind   string  `json:"kind"`
	Name   string  `json:"name"`
	OK     bool    `json:"ok"`
	Detail *string `json:"detail"`
}
type moduleCapability struct {
	Feature string          `json:"feature"`
	Status  string          `json:"status"`
	Reasons []string        `json:"reasons"`
	Fixes   []string        `json:"fixes"`
	Deps    []capabilityDep `json:"deps"`
}
type supportBundle struct {
	Version                   string             `json:"version"`
	Settings                  any                `json:"settings"`
	Capabilities              []moduleCapability `json:"capabilities"`
	RecentAudit               []any              `json:"recent_audit"`
	MigrationLevel            int64              `json:"migration_level"`
	RedactionHits             int                `json:"redaction_hits"`
	OrphanedWorkflowRunsSwept uint64             `json:"orphaned_workflow_runs_swept"`
}
type capabilityHostOptions struct {
	Environment       []string
	Runner            meta.Runner
	LSP               *lsp.Registry
	OrphanedRunsSwept func() uint64
	Now               func() time.Time
	Version           string
	GitDisabled       bool
	GitAccounts       func(context.Context) ([]gitCapabilityAccount, error)
}
type capabilityService struct {
	store       *state.Store
	providers   *meta.Registry
	environment []string
	runner      meta.Runner
	lsp         *lsp.Registry
	swept       func() uint64
	now         func() time.Time
	version     string
	gitDisabled bool
	gitAccounts func(context.Context) ([]gitCapabilityAccount, error)
	gate        chan struct{}
	valid       bool
	born        time.Time
	cached      []moduleCapability
}

func newCapabilityService(store *state.Store, providers *meta.Registry, o capabilityHostOptions) (*capabilityService, error) {
	if store == nil || store.Reader == nil || providers == nil || o.LSP == nil || o.OrphanedRunsSwept == nil {
		return nil, errors.New("capabilities require actual state, provider/LSP registries and runtime orphan-sweep metric")
	}
	if o.Runner == nil {
		o.Runner = meta.ProcessRunner{}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	gitAccounts := o.GitAccounts
	if gitAccounts == nil && !o.GitDisabled {
		gitAccounts = newDaemonGitCapabilityAccounts(store)
	}
	return &capabilityService{store: store, providers: providers, environment: append([]string{}, o.Environment...), runner: o.Runner, lsp: o.LSP, swept: o.OrphanedRunsSwept, now: o.Now, version: o.Version, gitDisabled: o.GitDisabled, gitAccounts: gitAccounts, gate: make(chan struct{}, 1)}, nil
}
func emptyCapability(feature string) moduleCapability {
	return moduleCapability{Feature: feature, Status: "missing_setup", Reasons: []string{}, Fixes: []string{}, Deps: []capabilityDep{}}
}
func capabilityStatus(deps []capabilityDep) string {
	if len(deps) == 0 {
		return "missing_setup"
	}
	good := 0
	for _, d := range deps {
		if d.OK {
			good++
		}
	}
	if good == len(deps) {
		return "ready"
	}
	if good > 0 {
		return "degraded"
	}
	return "missing_setup"
}
func capabilityDetail(v string) *string { return &v }
func cloneCapabilities(in []moduleCapability) []moduleCapability {
	out := make([]moduleCapability, len(in))
	for i, c := range in {
		out[i] = c
		out[i].Reasons = append([]string{}, c.Reasons...)
		out[i].Fixes = append([]string{}, c.Fixes...)
		out[i].Deps = append([]capabilityDep{}, c.Deps...)
		for j, d := range out[i].Deps {
			if d.Detail != nil {
				v := *d.Detail
				out[i].Deps[j].Detail = &v
			}
		}
	}
	return out
}
func (s *capabilityService) Capabilities(ctx context.Context) ([]moduleCapability, error) {
	select {
	case s.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.gate }()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if s.valid && s.now().Sub(s.born) < 5*time.Second {
		return cloneCapabilities(s.cached), nil
	}
	caps, e := s.build(ctx)
	if e != nil {
		return nil, e
	}
	s.cached = cloneCapabilities(caps)
	s.born = s.now()
	s.valid = true
	return caps, nil
}
func (s *capabilityService) whichSync(name string) *string {
	path := ""
	for _, item := range s.environment {
		if k, v, ok := strings.Cut(item, "="); ok && k == "PATH" {
			path = v
		}
	}
	for _, dir := range strings.Split(path, ":") {
		candidate := filepath.Join(dir, name)
		if filepath.IsAbs(name) {
			candidate = name
		}
		if info, e := os.Stat(candidate); e == nil && info.Mode().IsRegular() {
			return &candidate
		}
	}
	return nil
}
func (s *capabilityService) providerPresent(ctx context.Context, name string) bool {
	if s.whichSync(name) != nil {
		return true
	}
	limited, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, e := s.runner.Run(limited, "which", []string{name}, false)
	return e == nil
}
func (s *capabilityService) capSessions(ctx context.Context) moduleCapability {
	out := emptyCapability("sessions")
	names := s.providers.Names()
	if len(names) == 0 {
		out.Reasons = append(out.Reasons, "No agent providers are registered.")
		out.Fixes = append(out.Fixes, "Add a provider in Settings → Providers.")
	}
	for _, name := range names {
		binary, ok := s.providers.ProgramFor(name)
		if !ok {
			binary = name
		}
		found := s.providerPresent(ctx, binary)
		if !found {
			out.Reasons = append(out.Reasons, fmt.Sprintf("Agent CLI '%s' (%s) not found on PATH.", name, binary))
			out.Fixes = append(out.Fixes, fmt.Sprintf("Install '%s' or update its PATH in Settings → Providers.", name))
		}
		out.Deps = append(out.Deps, capabilityDep{"provider", name, found, s.whichSync(binary)})
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func (s *capabilityService) capLSP() moduleCapability {
	out := emptyCapability("lsp")
	for _, r := range s.lsp.DetectAll() {
		if !r.Available {
			out.Reasons = append(out.Reasons, fmt.Sprintf("LSP server for '%s' not found on PATH.", r.Lang))
			if r.InstallCommand != nil {
				out.Fixes = append(out.Fixes, "Run: "+*r.InstallCommand)
			} else {
				out.Fixes = append(out.Fixes, fmt.Sprintf("Install a language server for '%s' and add it to PATH.", r.Lang))
			}
		}
		var detail *string
		if r.Available {
			detail = capabilityDetail(r.Command)
		}
		out.Deps = append(out.Deps, capabilityDep{"lsp", r.Lang, r.Available, detail})
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func (s *capabilityService) capMCP(ctx context.Context, spaces []workspaces.Workspace) moduleCapability {
	out := emptyCapability("mcp")
	repo := mcprepo.NewLegacy(s.store)
	for _, ws := range spaces {
		servers, _ := repo.ListForWorkspace(ctx, ws.ID)
		for _, v := range servers {
			out.Deps = append(out.Deps, capabilityDep{"mcp", v.Name, v.Enabled, capabilityDetail("workspace:" + ws.Name)})
			if !v.Enabled {
				out.Reasons = append(out.Reasons, fmt.Sprintf("MCP server '%s' is configured but disabled.", v.Name))
				out.Fixes = append(out.Fixes, fmt.Sprintf("Enable '%s' in Settings → MCP Servers.", v.Name))
			}
		}
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func (s *capabilityService) capChannels(ctx context.Context, spaces []workspaces.Workspace) moduleCapability {
	out := emptyCapability("channels")
	repo := channelsrepo.NewIntegrationsRepo(s.store)
	for _, ws := range spaces {
		values, _ := repo.List(ctx, ws.ID)
		for _, v := range values {
			channel := string(v.Channel)
			ok := v.Enabled && v.HasBotToken && (channel != "slack" || v.HasAppToken)
			if !ok {
				if !v.HasBotToken {
					out.Reasons = append(out.Reasons, fmt.Sprintf("Channel '%s' in workspace '%s' is missing a bot token.", channel, ws.Name))
					out.Fixes = append(out.Fixes, fmt.Sprintf("Add a bot token for '%s' in Settings → Channels.", channel))
				} else if !v.Enabled {
					out.Reasons = append(out.Reasons, fmt.Sprintf("Channel '%s' in workspace '%s' is disabled.", channel, ws.Name))
					out.Fixes = append(out.Fixes, fmt.Sprintf("Enable '%s' in Settings → Channels.", channel))
				}
			}
			out.Deps = append(out.Deps, capabilityDep{"channel", channel + "/" + ws.Name, ok, capabilityDetail(channel)})
		}
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func sourceProviderDebug(v string) string {
	switch v {
	case "github":
		return "Github"
	case "bitbucket":
		return "Bitbucket"
	case "gitlab":
		return "Gitlab"
	case "jira":
		return "Jira"
	case "linear":
		return "Linear"
	}
	return v
}
func (s *capabilityService) capGit(ctx context.Context) moduleCapability {
	out := emptyCapability("git")
	if s.gitDisabled || s.gitAccounts == nil {
		out.Status = "unavailable"
		out.Reasons = append(out.Reasons, "Built-in Git runtime is disabled in this edition.")
		return out
	}
	accounts, _ := s.gitAccounts(ctx)
	if len(accounts) == 0 {
		out.Reasons = append(out.Reasons, "No git accounts are configured.")
		out.Fixes = append(out.Fixes, "Add a GitHub or Bitbucket account in Settings → Git.")
	}
	for _, v := range accounts {
		ok := v.HasToken
		provider := sourceProviderDebug(v.Provider)
		if !ok {
			out.Reasons = append(out.Reasons, fmt.Sprintf("Git account '%s' (%s) is missing a token.", v.Username, provider))
			out.Fixes = append(out.Fixes, fmt.Sprintf("Re-authenticate '%s' in Settings → Git.", v.Username))
		}
		out.Deps = append(out.Deps, capabilityDep{"git", v.Username, ok, capabilityDetail(provider)})
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func (s *capabilityService) capIssues(ctx context.Context) moduleCapability {
	out := emptyCapability("issues")
	accounts, _ := issues.NewRepository(s.store).ListAllAccounts(ctx)
	if len(accounts) == 0 {
		out.Reasons = append(out.Reasons, "No issue-tracker accounts are configured.")
		out.Fixes = append(out.Fixes, "Add a Jira or Confluence account in Settings → Integrations.")
	}
	for _, v := range accounts {
		ok := v.TokenRef != ""
		provider := sourceProviderDebug(string(v.Provider))
		if !ok {
			out.Reasons = append(out.Reasons, fmt.Sprintf("Issue account '%s' (%s) is missing a token.", v.BaseURL, provider))
			out.Fixes = append(out.Fixes, fmt.Sprintf("Re-authenticate '%s' in Settings → Integrations.", v.BaseURL))
		}
		out.Deps = append(out.Deps, capabilityDep{"issue", v.BaseURL, ok, capabilityDetail(provider)})
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func (s *capabilityService) capDB(ctx context.Context, spaces []workspaces.Workspace) moduleCapability {
	out := emptyCapability("db")
	repo := connectionsrepo.New(s.store)
	for _, ws := range spaces {
		conns, _ := repo.ListVisible(ctx, ws.ID)
		for _, v := range conns {
			ok := v.Kind == connectionsrepo.Custom || v.SecretRef != nil && *v.SecretRef != ""
			if !ok {
				out.Reasons = append(out.Reasons, fmt.Sprintf("Connection '%s' (%s) may be missing credentials.", v.Name, v.Kind))
				out.Fixes = append(out.Fixes, fmt.Sprintf("Edit '%s' in Connections and add credentials.", v.Name))
			}
			out.Deps = append(out.Deps, capabilityDep{"db", v.Name, ok, capabilityDetail(string(v.Kind))})
		}
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func (s *capabilityService) capBrokers(ctx context.Context, spaces []workspaces.Workspace) moduleCapability {
	out := emptyCapability("brokers")
	repo := brokersrepo.NewClusters(s.store)
	for _, ws := range spaces {
		clusters, _ := repo.ListVisible(ctx, ws.ID)
		for _, v := range clusters {
			ok := strings.TrimSpace(v.BootstrapServers) != ""
			if !ok {
				out.Reasons = append(out.Reasons, fmt.Sprintf("Broker cluster '%s' has no bootstrap servers configured.", v.Name))
				out.Fixes = append(out.Fixes, fmt.Sprintf("Edit '%s' in Brokers and add broker addresses.", v.Name))
			}
			out.Deps = append(out.Deps, capabilityDep{"broker", v.Name, ok, capabilityDetail(v.SecurityProtocol)})
		}
	}
	out.Status = capabilityStatus(out.Deps)
	return out
}
func (s *capabilityService) build(ctx context.Context) ([]moduleCapability, error) {
	sessions := s.capSessions(ctx)
	language := s.capLSP()
	// Each source builder resolves the actual workspace snapshot independently.
	// Retain that order rather than caching repository errors across modules.
	spaces, _ := workspaces.New(s.store).ListAll(ctx)
	mcp := s.capMCP(ctx, spaces)
	spaces, _ = workspaces.New(s.store).ListAll(ctx)
	channels := s.capChannels(ctx, spaces)
	git := s.capGit(ctx)
	issues := s.capIssues(ctx)
	spaces, _ = workspaces.New(s.store).ListAll(ctx)
	db := s.capDB(ctx, spaces)
	spaces, _ = workspaces.New(s.store).ListAll(ctx)
	brokers := s.capBrokers(ctx, spaces)
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return []moduleCapability{sessions, language, mcp, channels, git, issues, db, brokers}, nil
}
func decodeSupportJSON(raw []byte) any {
	var value any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return nil
	}
	return value
}
func (s *capabilityService) SupportBundle(ctx context.Context) (supportBundle, error) {
	out := supportBundle{Version: s.version, RecentAudit: []any{}}
	rawSettings, e := settings.New(s.store).All(ctx)
	if e != nil {
		rawSettings = map[string]json.RawMessage{}
	}
	settingsValue := map[string]any{}
	for k, raw := range rawSettings {
		settingsValue[k] = decodeSupportJSON(raw)
	}
	redacted := redact.RedactJSON(settingsValue)
	out.Settings = redacted.Value
	for _, hit := range redacted.Hits {
		out.RedactionHits += hit.Count
	}
	// Support intentionally refreshes instead of consuming the five-second cache.
	out.Capabilities, e = s.build(ctx)
	if e != nil {
		return out, e
	}
	limit := int64(25)
	rows, e := audit.New(s.store).List(ctx, audit.AuditLogQuery{Limit: &limit})
	if e != nil {
		rows = []audit.AuditEntry{}
	}
	values := make([]any, 0, len(rows))
	for _, row := range rows {
		raw, e := json.Marshal(row)
		if e != nil {
			values = append(values, nil)
		} else {
			values = append(values, decodeSupportJSON(raw))
		}
	}
	cleaned := redact.RedactJSON(values)
	for _, hit := range cleaned.Hits {
		out.RedactionHits += hit.Count
	}
	if rows, ok := cleaned.Value.([]any); ok {
		out.RecentAudit = rows
	}
	if e = s.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM _sqlx_migrations WHERE success=TRUE").Scan(&out.MigrationLevel); e != nil {
		out.MigrationLevel = 0
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	out.OrphanedWorkflowRunsSwept = s.swept()
	return out, nil
}
