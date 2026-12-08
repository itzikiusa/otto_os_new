//go:build otto_git_plugin_only

package daemon

import (
	"context"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workflows"
)

const builtinGitEditionDisabled = true

type daemonGitStore = *neutralDaemonGitStore
type daemonGitOptions = neutralDaemonGitOptions

type neutralDaemonGitStore struct {
	store *state.Store
}

func (s *neutralDaemonGitStore) UsesStore(store *state.Store) bool {
	return s != nil && store != nil && s.store == store
}

type neutralDaemonGitOptions struct {
	GitBinary   string
	Environment []string
}

func borrowWorkflowGit(gitHTTPService) *workflows.WorkflowGitHost {
	return nil
}

// composeBuiltinGit excludes otto/internal/githttp and otto/internal/gitservice
// from the otto_git_plugin_only edition build graph (0 compiled imports of
// internal/gitservice, internal/githttp, or internal/gitprovider across cmd/ and
// all non-Git internal/ packages). Every decoupled host boundary runs in typed
// neutral mode with fail-closed refusals.
func composeBuiltinGit(_ context.Context, store *state.Store, _ *auth.Repo, _ *events.Bus, _ authRoutePolicy, options BootOptions, _ *proofRuntime, _ *spa.FirstPartyPluginUI) (gitHTTPService, daemonGitStore, daemonGitOptions, *workflows.WorkflowGitHost, error) {
	opts := neutralDaemonGitOptions{Environment: append([]string{}, options.Environment...)}
	return nil, &neutralDaemonGitStore{store: store}, opts, nil, nil
}

func newDaemonGitCapabilityAccounts(*state.Store) func(context.Context) ([]gitCapabilityAccount, error) {
	return nil
}

func newDaemonHandoverGitEnricher(daemonGitStore, daemonGitOptions) func(context.Context, sessionmodel.Session) (string, error) {
	return nil
}
