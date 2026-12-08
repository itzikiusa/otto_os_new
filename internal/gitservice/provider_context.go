package gitservice

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"strings"
)

// SecretReader borrows only token reads. The account row persists opaque refs.
type SecretReader interface {
	Get(string) (string, bool, error)
}

// ProviderContextOptions supplies the actual host remote reader and workspace
// authority. Remote refresh remains ordered before account lookup, and denied
// account adoption leaves a viewer's ephemeral resolution usable as in source.
type ProviderContextOptions struct {
	Store            *Store
	Secrets          SecretReader
	RefreshRemote    func(context.Context, Repo) (Repo, error)
	CanEditWorkspace func(context.Context, auth.Context, string) error
	ProviderFactory  func(Account, string) (GitProvider, error)
}

func providerInvalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func providerStringEqual(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func MakeAccountProvider(account Account, secrets SecretReader, factory func(Account, string) (GitProvider, error)) (GitProvider, error) {
	token, present, err := secrets.Get(account.TokenRef)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, providerInvalid("token missing for git account " + account.ID)
	}
	if factory != nil {
		return factory(account, token)
	}
	return MakeProvider(account, token)
}
func ResolveAccount(ctx context.Context, store *Store, user identity.User, explicit, provider, remote *string) (*string, error) {
	if explicit != nil {
		account, err := store.GetAccount(ctx, *explicit)
		if err != nil {
			return nil, err
		}
		if err := auth.AuthorizeOwner(account, user); err != nil {
			return nil, err
		}
		return &account.ID, nil
	}
	if provider == nil {
		return nil, nil
	}
	accounts, err := store.ListAccounts(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	matching := []Account{}
	for _, account := range accounts {
		if remote != nil && AccountMatchesRemote(account, *remote) {
			matching = append(matching, account)
		}
	}
	var owner *string
	if remote != nil {
		if _, reference, ok := DetectRemote(*remote); ok {
			owner = &reference.Owner
		}
	}
	selected := PickAccount(matching, *provider, owner)
	if selected == nil {
		return nil, nil
	}
	return &selected.ID, nil
}
func PickAccount(accounts []Account, provider string, owner *string) *Account {
	mine := []Account{}
	for _, account := range accounts {
		if account.Provider == provider {
			mine = append(mine, account)
		}
	}
	if len(mine) == 1 {
		return &mine[0]
	}
	if owner == nil {
		return nil
	}
	matches := []Account{}
	for _, account := range mine {
		if account.Namespace == nil {
			continue
		}
		namespace := strings.ToLower(strings.Trim(strings.TrimSpace(*account.Namespace), "/"))
		name := strings.ToLower(*owner)
		if namespace != "" && (name == namespace || strings.HasPrefix(name, namespace+"/")) {
			matches = append(matches, account)
		}
	}
	if len(matches) == 1 {
		return &matches[0]
	}
	return nil
}
func RefreshRepoRemote(ctx context.Context, store *Store, repo Repo, remote *string) (Repo, error) {
	var provider *string
	if remote != nil {
		if kind, _, ok := DetectRemote(*remote); ok {
			provider = &kind
		}
	}
	if providerStringEqual(repo.RemoteURL, remote) && providerStringEqual(repo.Provider, provider) {
		return repo, nil
	}
	var oldIdentity, newIdentity *string
	if repo.RemoteURL != nil {
		oldIdentity = ForgeIdentity(*repo.RemoteURL)
	}
	if remote != nil {
		newIdentity = ForgeIdentity(*remote)
	}
	keep := oldIdentity != nil && newIdentity != nil && *oldIdentity == *newIdentity
	return store.RefreshBinding(ctx, repo, remote, provider, keep)
}
func ResolveProviderContext(ctx context.Context, a auth.Context, repo Repo, o ProviderContextOptions) (GitProvider, RemoteRef, string, error) {
	if o.Store == nil || o.Secrets == nil || o.RefreshRemote == nil || o.CanEditWorkspace == nil {
		return nil, RemoteRef{}, "", core.Error{Kind: core.Internal, Detail: "git provider context requires store, secrets, remote refresh and workspace authority"}
	}
	refreshed, err := o.RefreshRemote(ctx, repo)
	if err != nil {
		return nil, RemoteRef{}, "", err
	}
	repo = refreshed
	if repo.Provider == nil {
		return nil, RemoteRef{}, "", providerInvalid("repo has no git provider")
	}
	accountID := repo.GitAccountID
	if accountID == nil {
		accountID, err = ResolveAccount(ctx, o.Store, a.EffectiveUser, nil, repo.Provider, repo.RemoteURL)
		if err != nil {
			return nil, RemoteRef{}, "", err
		}
		if accountID != nil && o.CanEditWorkspace(ctx, a, repo.WorkspaceID) == nil {
			if _, err = o.Store.SetRepoAccount(ctx, repo.ID, accountID); err != nil {
				return nil, RemoteRef{}, "", err
			}
		}
	}
	if accountID == nil {
		return nil, RemoteRef{}, "", providerInvalid("repo has no git account: link a " + *repo.Provider + " account to this repo (Git → repo card → Account)")
	}
	account, err := o.Store.GetAccount(ctx, *accountID)
	if err != nil {
		return nil, RemoteRef{}, "", err
	}
	if err = auth.AuthorizeOwner(account, a.EffectiveUser); err != nil {
		return nil, RemoteRef{}, "", err
	}
	if account.Provider != *repo.Provider {
		return nil, RemoteRef{}, "", providerInvalid("git account provider does not match repo provider")
	}
	if repo.RemoteURL == nil {
		return nil, RemoteRef{}, "", providerInvalid("repo has no remote url")
	}
	_, remote, ok := DetectRemote(*repo.RemoteURL)
	if !ok {
		return nil, remote, "", providerInvalid("unsupported remote: " + StripURLUserinfo(*repo.RemoteURL))
	}
	if err = CheckProviderRemoteReachable(account.Provider, *repo.RemoteURL, account.APIBaseURL); err != nil {
		return nil, remote, "", err
	}
	provider, err := MakeAccountProvider(account, o.Secrets, o.ProviderFactory)
	return provider, remote, account.ID, err
}
