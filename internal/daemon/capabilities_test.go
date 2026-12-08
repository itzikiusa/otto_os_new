//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/brokersrepo"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/connectionsrepo"
	"otto/internal/gitservice"
	"otto/internal/issues"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCapabilitySourceEightModulesAndMissingSetup(t *testing.T) {
	t.Parallel()
	s, _, _, runner := capServiceFixture(t)
	caps, e := s.Capabilities(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	want := []string{"sessions", "lsp", "mcp", "channels", "git", "issues", "db", "brokers"}
	if len(caps) != len(want) {
		t.Fatal(caps)
	}
	for i, c := range caps {
		if c.Feature != want[i] || c.Status != "missing_setup" || c.Deps == nil || c.Reasons == nil || c.Fixes == nil {
			t.Fatalf("module %d %+v", i, c)
		}
	}
	if runner.calls.Load() == 0 {
		t.Fatal("source which fallback not called")
	}
}
func TestCapabilitySourceFiveSecondCacheAndDeepCopies(t *testing.T) {
	t.Parallel()
	s, _, _, runner := capServiceFixture(t)
	now := time.Unix(10, 0)
	s.now = func() time.Time { return now }
	first, e := s.Capabilities(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	calls := runner.calls.Load()
	first[0].Deps[0].Name = "mutated"
	first[0].Reasons[0] = "mutated"
	now = now.Add(4999 * time.Millisecond)
	second, e := s.Capabilities(context.Background())
	if e != nil || runner.calls.Load() != calls || second[0].Deps[0].Name == "mutated" || second[0].Reasons[0] == "mutated" {
		t.Fatal(second, e)
	}
	now = now.Add(time.Millisecond)
	if _, e = s.Capabilities(context.Background()); e != nil || runner.calls.Load() <= calls {
		t.Fatal("expired cache", e)
	}
}
func TestCapabilitySourcePresenceDoesNotRequireExecutable(t *testing.T) {
	t.Parallel()
	s, _, _, runner := capServiceFixture(t)
	dir := t.TempDir()
	for _, name := range s.providers.Names() {
		if e := os.WriteFile(filepath.Join(dir, name), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	s.environment = []string{"PATH=" + dir}
	caps, e := s.Capabilities(context.Background())
	if e != nil || caps[0].Status != "ready" || runner.calls.Load() != 0 {
		t.Fatal(caps, e, runner.calls.Load())
	}
	for _, d := range caps[0].Deps {
		if !d.OK || d.Detail == nil || !strings.HasPrefix(*d.Detail, dir) {
			t.Fatal(d)
		}
	}
}
func TestCapabilitySourceSupportRedactsSettingsAndAudit(t *testing.T) {
	t.Parallel()
	s, f, _, _ := capServiceFixture(t)
	ctx := context.Background()
	const password = "hunter2-smtp-pass"
	const bearer = "sk9f8e7d6c5b4a3f2e1d0c9b8a7"
	const email = "alice.leak@example.com"
	const token = "detailtok-5a4b3c2d1e0f"
	if e := settings.New(f.store).Put(ctx, "mailer", json.RawMessage(`{"smtp":{"host":"smtp.example.com","password":"`+password+`"}}`)); e != nil {
		t.Fatal(e)
	}
	if e := settings.New(f.store).Put(ctx, "webhook_auth", json.RawMessage(`"Bearer `+bearer+`"`)); e != nil {
		t.Fatal(e)
	}
	target := email
	detail := json.RawMessage(`{"token":"` + token + `","note":"kept"}`)
	if _, e := audit.New(f.store).Insert(ctx, audit.NewAuditEntry{Action: "user.invite", Target: &target, Detail: &detail}); e != nil {
		t.Fatal(e)
	}
	bundle, e := s.SupportBundle(ctx)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(bundle)
	if e != nil {
		t.Fatal(e)
	}
	for _, secret := range []string{password, bearer, email, token} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("seeded secret leaked")
		}
	}
	var data map[string]any
	if e = json.Unmarshal(raw, &data); e != nil {
		t.Fatal(e)
	}
	if data["settings"].(map[string]any)["mailer"].(map[string]any)["smtp"].(map[string]any)["host"] != "smtp.example.com" {
		t.Fatal(data)
	}
	found := false
	for _, v := range data["recent_audit"].([]any) {
		row := v.(map[string]any)
		if row["action"] == "user.invite" {
			found = true
			if row["detail"].(map[string]any)["note"] != "kept" {
				t.Fatal(row)
			}
		}
	}
	if !found || bundle.RedactionHits < 4 || bundle.OrphanedWorkflowRunsSwept != 17 || bundle.MigrationLevel <= 0 {
		t.Fatal(bundle)
	}
}

func TestCapabilityActualRepositorySignals(t *testing.T) {
	t.Parallel()
	s, f, token, _ := capServiceFixture(t)
	ctx := context.Background()
	a, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	owner := a.EffectiveUser.ID
	ws, e := workspaces.New(f.store).Create(ctx, "Capability private", t.TempDir(), owner)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct {
		name    string
		enabled bool
	}{{"enabled-mcp", true}, {"disabled-mcp", false}} {
		if _, e = mcprepo.NewLegacy(f.store).Create(ctx, mcp.NewLegacyServer{WorkspaceID: ws.ID, Name: v.name, Command: "never-execute", Args: []string{}, Env: map[string]string{}, Enabled: v.enabled, CreatedBy: owner}); e != nil {
			t.Fatal(e)
		}
	}
	bot := "opaque-bot-ref"
	if e = channelsrepo.NewIntegrationsRepo(f.store).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: ws.ID, Channel: channelmodel.Slack, Enabled: true, BotTokenRef: &bot}); e != nil {
		t.Fatal(e)
	}
	if _, e = gitservice.NewStore(f.store).CreateAccount(ctx, gitservice.NewAccount{UserID: owner, Provider: "github", Label: "private", Username: "private-git", TokenRef: "opaque-ref"}); e != nil {
		t.Fatal(e)
	}
	if _, e = issues.NewRepository(f.store).CreateAccount(ctx, issues.NewIssueAccount{UserID: owner, Provider: issues.Jira, Label: "private", Email: "private-email", TokenRef: "", BaseURL: "https://jira.example.invalid"}); e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct {
		name string
		kind connectionsrepo.ConnectionKind
	}{{"custom-no-secret", connectionsrepo.Custom}, {"mysql-no-secret", connectionsrepo.Mysql}} {
		if _, e = connectionsrepo.New(f.store).Create(ctx, connectionsrepo.NewConnection{WorkspaceID: &ws.ID, Name: v.name, Kind: v.kind, Params: json.RawMessage(`{}`), CreatedBy: owner, Environment: connectionsrepo.Dev}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = brokersrepo.NewClusters(f.store).Create(ctx, brokersrepo.NewBrokerCluster{WorkspaceID: &ws.ID, Name: "missing-broker", SecurityProtocol: "PLAINTEXT", Environment: "dev", CreatedBy: owner}); e != nil {
		t.Fatal(e)
	}
	caps, e := s.Capabilities(ctx)
	if e != nil {
		t.Fatal(e)
	}
	by := map[string]moduleCapability{}
	for _, c := range caps {
		by[c.Feature] = c
	}
	if by["mcp"].Status != "degraded" || len(by["mcp"].Reasons) != 1 || by["git"].Status != "ready" || by["issues"].Status != "missing_setup" || by["db"].Status != "degraded" || by["brokers"].Status != "missing_setup" {
		t.Fatal(caps)
	}
	ch := by["channels"]
	if len(ch.Deps) != 1 || ch.Deps[0].OK || len(ch.Reasons) != 0 || len(ch.Fixes) != 0 {
		t.Fatal("source missing app-token asymmetry", ch)
	}
	if by["git"].Deps[0].Detail == nil || *by["git"].Deps[0].Detail != "Github" {
		t.Fatal("source enum debug form")
	}
}
func TestCapabilitySourceCacheCancellation(t *testing.T) {
	t.Parallel()
	s, _, _, _ := capServiceFixture(t)
	s.gate <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := s.Capabilities(ctx); e == nil {
		t.Fatal("cache wait ignored cancellation")
	}
	<-s.gate
}
