//go:build !otto_git_plugin_only

package workflows

import (
	"context"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"testing"
)

type deniedGitSecrets struct{ reads int }

func (s *deniedGitSecrets) Get(string) (string, bool, error) {
	s.reads++
	return "fixture-token", true, nil
}

func TestWorkflowPushCredentialAuthorizesBeforeSecretRead(t *testing.T) {
	s, store, _, _ := workflowService(t)
	_ = s
	git := gitservice.NewStore(store.db)
	ctx := context.Background()
	account, e := git.CreateAccount(ctx, gitservice.NewAccount{UserID: "u", Provider: "github", TokenRef: "fixture"})
	if e != nil {
		t.Fatal(e)
	}
	secrets := &deniedGitSecrets{}
	host := WorkflowGitHost{Store: git, ProviderContext: gitservice.ProviderContextOptions{Secrets: secrets}}
	repo := gitservice.Repo{GitAccountID: &account.ID}
	_, e = host.pushCredential(ctx, repo, identity.User{ID: "different-user"})
	if e == nil || secrets.reads != 0 {
		t.Fatal("foreign account reached credential read", e, secrets.reads)
	}
	_, e = host.pushCredential(ctx, repo, identity.User{ID: "u"})
	if e != nil || secrets.reads != 1 {
		t.Fatal(e, secrets.reads)
	}
}

func TestMatchWorkflowRepoPathUsesDeepestComponentPrefixAndFirstTie(t *testing.T) {
	rows := []gitservice.Repo{{ID: "root", Path: "/private/tree"}, {ID: "nested", Path: "/private/tree/nested"}, {ID: "tie", Path: "/private/tree/nested"}}
	if got := matchWorkflowRepoPath(rows, "/private/tree/nested/file"); got == nil || got.ID != "nested" {
		t.Fatal(got)
	}
	if got := matchWorkflowRepoPath(rows, "/private/tree-other/file"); got != nil {
		t.Fatal(got)
	}
}
