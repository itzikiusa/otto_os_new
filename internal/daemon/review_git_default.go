//go:build !otto_git_plugin_only

package daemon

import (
	"otto/internal/events"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/review"
	"otto/internal/sessionmanager"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func newDaemonReviewRuntimeOptions(store *state.Store, repo *review.Repository, manager *sessionmanager.Manager, providers *meta.Registry, resolver *providerresolve.Resolver, bus *events.Bus, feedback *improve.FeedbackService, temp string, o reviewHostOptions) review.RuntimeOptions {
	return review.RuntimeOptions{
		Reviews:       repo,
		Users:         identity.New(store),
		Workspaces:    workspaces.New(store),
		GitStore:      o.Git,
		Manager:       manager,
		Runs:          o.Database.assistant.turns,
		Registry:      providers,
		Resolver:      resolver,
		Library:       o.Library,
		Trust:         sessionmanager.NewTrustStore(o.Home),
		Settings:      settings.New(store),
		Events:        bus,
		Findings:      findingsrepo.New(store),
		FindingEvents: findingsrepo.NewEvents(store),
		Proof:         o.Proof.service,
		Feedback:      feedback,
		Home:          o.Home,
		TempDir:       temp,
		GitOptions:    o.GitOptions,
	}
}
