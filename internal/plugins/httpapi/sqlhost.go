package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/plugins/protocol"
	"otto/internal/secrets"
	"otto/internal/state"
)

// AgentRunner is the real headless-agent runtime seam. A nil runner is an
// explicit operational error; the host never fabricates an agent response.
type AgentRunner interface {
	Run(context.Context, protocol.AgentRunRequest) (string, error)
}
type AgentRunnerFunc func(context.Context, protocol.AgentRunRequest) (string, error)

func (f AgentRunnerFunc) Run(ctx context.Context, request protocol.AgentRunRequest) (string, error) {
	return f(ctx, request)
}

type SQLHost struct {
	store   *state.Store
	secrets secrets.SecretStore
	agents  AgentRunner
}

func NewSQLHost(store *state.Store, secrets secrets.SecretStore, agents AgentRunner) *SQLHost {
	return &SQLHost{store: store, secrets: secrets, agents: agents}
}
func (h *SQLHost) Repos(ctx context.Context) ([]protocol.HostRepo, error) {
	rows, err := h.store.Reader.QueryContext(ctx, "SELECT id,name,path,remote_url,created_at FROM repos ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.HostRepo{}
	for rows.Next() {
		var p protocol.HostRepo
		var remote sql.NullString
		var created string
		if err := rows.Scan(&p.ID, &p.Name, &p.Path, &remote, &created); err != nil {
			return nil, err
		}
		if _, err := chronotime.ParseRFC3339(created); err != nil {
			return nil, err
		}
		if remote.Valid {
			p.RemoteURL = &remote.String
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type issueAccount struct {
	protocol.HostJiraAccount
	provider, tokenRef string
}

func accountRow(row interface{ Scan(...any) error }) (issueAccount, error) {
	var a issueAccount
	var base, expires sql.NullString
	var created string
	err := row.Scan(&a.ID, &a.provider, &a.Label, &a.Email, &a.tokenRef, &base, &expires, &created)
	if err != nil {
		return a, err
	}
	if a.provider != "jira" && a.provider != "linear" {
		return a, errors.New("bad issue provider")
	}
	if _, err := chronotime.ParseRFC3339(created); err != nil {
		return a, err
	}
	if expires.Valid {
		if _, err := chronotime.ParseRFC3339(expires.String); err != nil {
			return a, err
		}
	}
	a.BaseURL = base.String
	return a, nil
}

const accountColumns = "id,provider,label,username,token_ref,api_base_url,token_expires_at,created_at"

func (h *SQLHost) JiraAccounts(ctx context.Context) ([]protocol.HostJiraAccount, error) {
	rows, err := h.store.Reader.QueryContext(ctx, "SELECT "+accountColumns+" FROM issue_accounts ORDER BY created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.HostJiraAccount{}
	for rows.Next() {
		account, err := accountRow(rows)
		if err != nil {
			continue
		}
		if account.provider == "jira" {
			out = append(out, account.HostJiraAccount)
		}
	}
	return out, rows.Err()
}

// The source Jira credential endpoint returns these two 404 failures as plain
// strings. Keep their domain status without changing other host error messages.
type jiraCredentialNotFound string

func (e jiraCredentialNotFound) Error() string { return string(e) }
func (e jiraCredentialNotFound) Unwrap() error {
	return core.Error{Kind: core.NotFound, Detail: string(e)}
}

func (h *SQLHost) JiraCredentials(ctx context.Context, id string) (protocol.HostJiraCredentials, error) {
	a, err := accountRow(h.store.Reader.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM issue_accounts WHERE id = ?", id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.HostJiraCredentials{}, core.Error{Kind: core.NotFound, Detail: "issue account"}
		}
		return protocol.HostJiraCredentials{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprint("issue account: ", err)}
	}
	if a.provider != "jira" {
		return protocol.HostJiraCredentials{}, jiraCredentialNotFound("not a Jira account")
	}
	if h.secrets == nil {
		return protocol.HostJiraCredentials{}, errors.New("plugin host secret store is unavailable")
	}
	token, ok, err := h.secrets.Get(a.tokenRef)
	if err != nil {
		return protocol.HostJiraCredentials{}, err
	}
	if !ok {
		return protocol.HostJiraCredentials{}, jiraCredentialNotFound("token missing")
	}
	return protocol.HostJiraCredentials{BaseURL: a.BaseURL, Email: a.Email, Token: token}, nil
}
func (h *SQLHost) RunAgent(ctx context.Context, req protocol.AgentRunRequest) (string, error) {
	provider := ""
	if req.Provider != nil {
		provider = strings.TrimSpace(*req.Provider)
	}
	if provider == "" {
		provider = h.defaultProvider(ctx)
	}
	if provider != "claude" && provider != "codex" {
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("provider %q has no headless runner (supported: claude, codex)", provider)}
	}
	if h.agents == nil {
		return "", errors.New("plugin host headless agent runtime is unavailable")
	}
	req.Provider = &provider
	if req.Cwd == nil {
		cwd := "."
		req.Cwd = &cwd
	}
	if provider == "codex" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, protocol.CodexRunTimeout)
		defer cancel()
	}
	// Claude's 180-second parameter is a progress-stall window inside the real
	// PTY runtime, not a request wall deadline. Delegate that runtime unchanged.
	return h.agents.Run(ctx, req)
}

// Only explicitly owned default Codex resources belong to the HTTP host. An
// injected custom runner and the shared Claude orchestrator remain borrowed.
func (h *SQLHost) closeOwnedAgents(ctx context.Context) error {
	switch runner := h.agents.(type) {
	case HeadlessAgents:
		return runner.Close(ctx)
	case *HeadlessAgents:
		if runner == nil {
			return errors.New("plugin HeadlessAgents configuration is nil")
		}
		return runner.Close(ctx)
	}
	return nil
}

func (h *SQLHost) ownedAgentsShutdownComplete() bool {
	switch runner := h.agents.(type) {
	case HeadlessAgents:
		return runner.Codex.ShutdownComplete()
	case *HeadlessAgents:
		if runner == nil {
			return false
		}
		return runner.Codex.ShutdownComplete()
	}
	return true
}
