//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/core"
	"otto/internal/gitservice"
)

func (s *Service) transportCredential(ctx context.Context, repo gitservice.Repo) *gitservice.TransportCredential {
	if repo.GitAccountID == nil {
		return nil
	}
	account, err := s.gitStore.GetAccount(ctx, *repo.GitAccountID)
	if err != nil {
		return nil
	}
	token, present, err := s.o.Secrets.Get(account.TokenRef)
	if err != nil || !present {
		return nil
	}
	credential, err := gitservice.NewTransportCredential(token, account, repo.RemoteURL)
	if err != nil {
		return nil
	}
	return &credential
}

// Source bound_provider_ctx refreshes the actual remote and never auto-adopts a
// caller's account. Reachability is checked before reading its secret.
func (s *Service) boundProvider(ctx context.Context, repo gitservice.Repo) (gitservice.GitProvider, gitservice.RemoteRef, error) {
	git := s.git(repo.Path)
	defer git.Close()
	repo, err := gitservice.RefreshRepoRemote(ctx, s.gitStore, repo, git.RemoteURL(ctx))
	if err != nil {
		return nil, gitservice.RemoteRef{}, err
	}
	invalid := func(message string) (gitservice.GitProvider, gitservice.RemoteRef, error) {
		return nil, gitservice.RemoteRef{}, core.Error{Kind: core.Invalid, Detail: message}
	}
	if repo.GitAccountID == nil {
		return invalid("repo has no git account")
	}
	account, err := s.gitStore.GetAccount(ctx, *repo.GitAccountID)
	if err != nil {
		return nil, gitservice.RemoteRef{}, err
	}
	if repo.Provider == nil {
		return invalid("repo has no git provider")
	}
	if account.Provider != *repo.Provider {
		return invalid("git account provider does not match repo provider")
	}
	if repo.RemoteURL == nil {
		return invalid("repo has no remote url")
	}
	_, remote, ok := gitservice.DetectRemote(*repo.RemoteURL)
	if !ok {
		return invalid("unsupported remote: " + gitservice.StripURLUserinfo(*repo.RemoteURL))
	}
	if err = gitservice.CheckProviderRemoteReachable(account.Provider, *repo.RemoteURL, account.APIBaseURL); err != nil {
		return nil, remote, err
	}
	provider, err := gitservice.MakeAccountProvider(account, s.o.Secrets, nil)
	return provider, remote, err
}
