//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"net/http"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/githttp"
	"otto/internal/gitread"
	"otto/internal/gitservice"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func composeGit(ctx context.Context, store *state.Store, tokens *auth.Repo, bus *events.Bus, policy authRoutePolicy, options BootOptions, proofOwner *proofRuntime, packages *spa.FirstPartyPluginUI) (*githttp.Handler, error) {
	resolve := func(r *http.Request) (auth.Context, error) { return gitread.Authenticate(tokens, r) }
	localOpts := gitservice.Options{PlanNormalizer: optionalGitPlanNormalizerFromEnv()}
	return githttp.New(githttp.Options{Store: gitservice.NewStore(store), Workspaces: workspaces.New(store), Secrets: options.Secrets, Events: bus, Resolve: resolve, Lifecycle: ctx, Proof: proofOwner.prHost, LocalOptions: localOpts,
		HistoryRead:     installedGitHistory(ctx, packages, lookupEnvFrom(options.Environment)),
		StatusRead:      installedGitStatus(ctx, packages, lookupEnvFrom(options.Environment)),
		DiffRead:        installedGitDiff(ctx, packages, lookupEnvFrom(options.Environment)),
		BlameRead:       installedGitBlame(ctx, packages, lookupEnvFrom(options.Environment)),
		UnstageWorker:   installedGitUnstage(packages, lookupEnvFrom(options.Environment)),
		StageWorker:     installedGitStage(packages, lookupEnvFrom(options.Environment)),
		LocalRefsWorker: installedGitLocalRefs(packages, lookupEnvFrom(options.Environment)),
		CheckoutWorker:  installedGitCheckout(packages, lookupEnvFrom(options.Environment)),
		StashWorker:     installedGitStash(packages, lookupEnvFrom(options.Environment)),
		HunkWorker:      installedGitHunk(packages, lookupEnvFrom(options.Environment)),
		CommitWorker:    installedGitCommit(packages, lookupEnvFrom(options.Environment)),
		Policy:          githttp.NewPolicy(store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) }),
	})
}
