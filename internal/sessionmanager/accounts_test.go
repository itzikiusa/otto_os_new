package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/accountsrepo"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

func clearAccountRoutes(t *testing.T) {
	t.Helper()
	for _, key := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL"} {
		t.Setenv(key, "")
	}
}

func TestNamedAccountUsesOwnerHomeFinalEnvContextAndSkipsDefaultTrust(t *testing.T) {
	clearAccountRoutes(t)
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	m.options.Isolated = false
	m.options.ProviderAccounts = accountsrepo.New(repo.Pool())
	m.options.ProviderAccountsRoot = filepath.Join(m.options.DataDir, "provider-accounts")
	account, e := m.options.ProviderAccounts.Create(ctx, "owner", "claude", "Private subscription")
	if e != nil {
		t.Fatal(e)
	}
	home := filepath.Join(m.options.ProviderAccountsRoot, account.ID)
	t.Setenv("ANTHROPIC_API_KEY", "fixture-inherited-credential")
	var scopes []*SpawnContext
	m.options.PreSpawnHook = PreSpawnHookFunc(func(_ context.Context, _ workspaces.Workspace, _, _ string, scope *SpawnContext) (Injection, error) {
		scopes = append(scopes, scope)
		return Injection{Env: [][2]string{{"CLAUDE_CONFIG_DIR", "stale-hook-home"}, {"ANTHROPIC_API_KEY", "stale-hook-credential"}}}, nil
	})
	provider := "claude"
	raw, _ := json.Marshal(map[string]string{"account_id": account.ID})
	spec := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf '%s\n%s\n' "$CLAUDE_CONFIG_DIR" "${ANTHROPIC_API_KEY-unset}" > "$HOME/account-result"; while IFS= read -r line; do :; done`}, CWD: &ws.RootPath, Env: [][2]string{}}
	row, e := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: raw}, &spec)
	if e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual child did not use isolated subscription home / credential removal", func() bool {
		b, _ := os.ReadFile(filepath.Join(m.options.Home, "account-result"))
		return string(b) == home+"\nunset\n"
	})
	if info, e := os.Stat(home); e != nil || !info.IsDir() {
		t.Fatalf("account home not prepared: %v", e)
	}
	obj := metadata(row.Meta)
	if stringField(obj, "account_label") != account.Label {
		t.Fatalf("server account label missing: %s", row.Meta)
	}
	if len(scopes) != 1 || scopes[0] == nil || scopes[0].ProviderHome == nil || *scopes[0].ProviderHome != home || scopes[0].Namespace != row.ID {
		t.Fatalf("context scope=%#v", scopes)
	}
	if _, e := os.Stat(filepath.Join(m.options.Home, ".claude.json")); !os.IsNotExist(e) {
		t.Fatalf("named account wrote default-home trust: %v", e)
	}
	old := m.LiveHandle(row.ID)
	t.Setenv("ANTHROPIC_BASE_URL", "https://fixture.invalid")
	_, e = m.Restart(ctx, row.ID, &spec)
	requireAuthorityError(t, e, core.Invalid, "subscription profile conflicts with ANTHROPIC_BASE_URL; use the default CLI account or resolve the provider routing policy before selecting this profile")
	if m.LiveHandle(row.ID) != old {
		t.Fatal("failed account validation retired working process")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "")
	if _, e = m.Restart(ctx, row.ID, &spec); e != nil {
		t.Fatal(e)
	}
	if len(scopes) != 3 || scopes[2] == nil || scopes[2].ProviderHome == nil || *scopes[2].ProviderHome != home {
		t.Fatalf("restart lost account context: %#v", scopes)
	}
}

func TestNamedAccountRefusalsDoNotPersistOrSpawn(t *testing.T) {
	clearAccountRoutes(t)
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	m.options.ProviderAccounts = accountsrepo.New(repo.Pool())
	m.options.ProviderAccountsRoot = t.TempDir()
	account, e := m.options.ProviderAccounts.Create(ctx, "owner", "codex", "Codex only")
	if e != nil {
		t.Fatal(e)
	}
	provider := "claude"
	spec := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "exit 99"}, CWD: &ws.RootPath, Env: [][2]string{}}
	for _, tc := range []struct {
		name, raw string
		kind      core.Kind
		detail    string
	}{
		{"malformed", `{"account_id":42}`, core.Invalid, "account_id must be a nonempty profile ID or null"},
		{"missing", `{"account_id":"not-owned"}`, core.NotFound, "provider account is missing or belongs to another user; choose an account you own"},
		{"wrong provider", `{"account_id":"` + account.ID + `"}`, core.Invalid, "selected account belongs to a different provider"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(tc.raw)}, &spec)
			requireAuthorityError(t, e, tc.kind, tc.detail)
		})
	}
	rows, e := repo.ListByWorkspace(ctx, ws.ID)
	if e != nil || len(rows) != 0 || m.LiveCount() != 0 {
		t.Fatalf("account refusal persisted/spawned: %#v %v", rows, e)
	}
}

func TestRestartAccountValidatesRematerializedContextBeforeRetiring(t *testing.T) {
	clearAccountRoutes(t)
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	m.options.ProviderAccounts = accountsrepo.New(repo.Pool())
	m.options.ProviderAccountsRoot = t.TempDir()
	account, e := m.options.ProviderAccounts.Create(ctx, "owner", "claude", "Private")
	if e != nil {
		t.Fatal(e)
	}
	provider := "claude"
	raw, _ := json.Marshal(map[string]string{"account_id": account.ID})
	spec := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}}
	row, e := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: raw}, &spec)
	if e != nil {
		t.Fatal(e)
	}
	old := m.LiveHandle(row.ID)
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: [][2]string{{"ANTHROPIC_BASE_URL", "https://fixture.invalid"}}}, nil
	})
	_, e = m.Restart(ctx, row.ID, &spec)
	requireAuthorityError(t, e, core.Invalid, "subscription profile conflicts with ANTHROPIC_BASE_URL; use the default CLI account or resolve the provider routing policy before selecting this profile")
	if m.LiveHandle(row.ID) != old {
		t.Fatal("rematerialized routing conflict retired the working generation")
	}
}
