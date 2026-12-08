package agentrun

import (
	"encoding/json"
	"otto/internal/accountsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceExactInjectedTranscriptRoots(t *testing.T) {
	root := t.TempDir()
	accounts := filepath.Join(root, "provider-accounts")
	f := newManagedFixture(t, nil, func(o *sessionmanager.Options, s *state.Store) {
		o.ProviderAccounts = accountsrepo.New(s)
		o.ProviderAccountsRoot = accounts
	})
	claude := filepath.Join(root, "claude-projects")
	t.Setenv(transcript.RootsEnvironment, claude+":"+filepath.Join(root, "codex"))
	cwd := "/work/my repo_1.x"
	row := sessionmodel.Session{Provider: "claude", ProviderSessionID: str("psid-1"), Meta: json.RawMessage(`null`)}
	expected := filepath.Join(claude, transcript.EncodeCWD(cwd), "psid-1.jsonl")
	if got := f.service.claudePath(row, cwd); got == nil || *got != expected {
		t.Fatal(got)
	}
	row.Meta = json.RawMessage(`{"account_id":"acct"}`)
	if got := f.service.claudePath(row, cwd); got == nil || *got != expected {
		t.Fatal(got)
	}
	t.Setenv(transcript.RootsEnvironment, "")
	row.ProviderSessionID = str("p")
	if got := f.service.claudePath(row, cwd); got == nil || !strings.HasPrefix(*got, filepath.Join(accounts, "acct", "projects")+string(filepath.Separator)) {
		t.Fatal(got)
	}
	row.Provider = "codex"
	if f.service.claudePath(row, cwd) != nil {
		t.Fatal("codex got Claude path")
	}
	row.Provider = "claude"
	row.ProviderSessionID = nil
	if f.service.claudePath(row, cwd) != nil {
		t.Fatal("missing provider ID got path")
	}
}
