//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"fmt"
	"strings"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/githttp"
	"otto/internal/gitservice"
	"otto/internal/sessionmodel"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workflows"
)

const builtinGitEditionDisabled = false

type daemonGitStore = *gitservice.Store
type daemonGitOptions = gitservice.Options

func borrowWorkflowGit(git gitHTTPService) *workflows.WorkflowGitHost {
	h, ok := git.(*githttp.Handler)
	if !ok || h == nil {
		return nil
	}
	binding := h.BorrowProviderBinding()
	return &workflows.WorkflowGitHost{
		Store:           binding.Store,
		Options:         binding.LocalOptions,
		ProviderContext: binding.Context,
		Proof:           binding.Proof,
	}
}

func composeBuiltinGit(ctx context.Context, store *state.Store, tokens *auth.Repo, bus *events.Bus, policy authRoutePolicy, options BootOptions, proofOwner *proofRuntime, packages *spa.FirstPartyPluginUI) (gitHTTPService, daemonGitStore, daemonGitOptions, *workflows.WorkflowGitHost, error) {
	if builtinGitDisabled(options) {
		opts := gitservice.Options{Lifecycle: ctx, Environment: append([]string{}, options.Environment...)}
		return nil, gitservice.NewStore(store), opts, nil, nil
	}
	h, err := composeGit(ctx, store, tokens, bus, policy, options, proofOwner, packages)
	if err != nil {
		return nil, nil, gitservice.Options{}, nil, err
	}
	wfHost := borrowWorkflowGit(h)
	return h, wfHost.Store, wfHost.Options, wfHost, nil
}

func newDaemonGitCapabilityAccounts(store *state.Store) func(context.Context) ([]gitCapabilityAccount, error) {
	gitStore := gitservice.NewStore(store)
	return func(ctx context.Context) ([]gitCapabilityAccount, error) {
		accounts, err := gitStore.ListAllAccounts(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]gitCapabilityAccount, 0, len(accounts))
		for i := range accounts {
			out = append(out, gitCapabilityAccount{
				Username: accounts[i].Username,
				Provider: accounts[i].Provider,
				HasToken: accounts[i].TokenRef != "",
			})
		}
		return out, nil
	}
}

func newDaemonHandoverGitEnricher(gitStore daemonGitStore, gitOptions daemonGitOptions) func(context.Context, sessionmodel.Session) (string, error) {
	if gitStore == nil {
		return nil
	}
	return func(ctx context.Context, source sessionmodel.Session) (string, error) {
		repos, e := gitStore.ListRepos(ctx, source.WorkspaceID)
		if e != nil {
			return "", e
		}
		var selected *gitservice.Repo
		for i := range repos {
			r := &repos[i]
			if strings.HasPrefix(source.CWD, r.Path) && (selected == nil || len(r.Path) > len(selected.Path)) {
				selected = r
			}
		}
		if selected == nil {
			return "", nil
		}
		options := gitOptions
		options.Lifecycle = ctx
		local := gitservice.New(selected.Path, options)
		defer local.Close()
		st, e := local.Status(ctx)
		if e != nil {
			return "", e
		}
		commits, _ := local.Log(ctx, gitservice.LogOptions{Limit: 8})
		return handoverGitDigest(st, commits), nil
	}
}

func handoverGitDigest(status gitservice.RepoStatus, commits []gitservice.CommitInfo) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Branch: %s", status.Branch)
	if status.Ahead > 0 || status.Behind > 0 {
		fmt.Fprintf(&out, " (ahead %d, behind %d)", status.Ahead, status.Behind)
	}
	out.WriteByte('\n')
	if len(status.Changes) == 0 {
		out.WriteString("Working tree clean.\n")
	} else {
		fmt.Fprintf(&out, "Changed files (%d):\n", len(status.Changes))
		for i, c := range status.Changes {
			if i >= 40 {
				break
			}
			fmt.Fprintf(&out, "  %s %s\n", c.Kind, c.Path)
		}
		if len(status.Changes) > 40 {
			fmt.Fprintf(&out, "  …and %d more\n", len(status.Changes)-40)
		}
	}
	if len(commits) > 0 {
		out.WriteString("Recent commits:\n")
		for i, c := range commits {
			if i >= 8 {
				break
			}
			fmt.Fprintf(&out, "  %s %s\n", c.ShortSHA, c.Subject)
		}
	}
	return out.String()
}
