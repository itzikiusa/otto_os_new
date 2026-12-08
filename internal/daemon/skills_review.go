package daemon

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skillrepo"
	"otto/internal/skillreview"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
)

// The domain owner borrows the selected host's actual turn/Orchestrator,
// manager, registry, library and trust objects. These are captured host inputs,
// never request values or ambient environment fallbacks. This is SkillReview,
// distinct from the PR/code-review Runtime and from the pending Eval executor.
type skillsReviewHostOptions struct {
	Database                 *databaseRuntime
	Library                  *contextengine.Library
	Trust                    *sessionmanager.TrustStore
	Home, CodexHome, TempDir string
	Roots                    transcript.RootsEnv
}

func copySkillsReviewRoots(roots transcript.RootsEnv) transcript.RootsEnv {
	if roots.CodexHome != nil {
		home := *roots.CodexHome
		roots.CodexHome = &home
	}
	return roots
}

// composeSkillsReview is inert: no staging, trust write, transcript scan,
// provider lookup, PTY spawn or producer activation. The returned concrete
// Runtime is passed unchanged to composeSkillsHTTP. Root closes/joins HTTP,
// then Runtime.Close, before releasing its borrowed DB/Manager/Bus/Store.
func composeSkillsReview(parent context.Context, store *state.Store, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, o skillsReviewHostOptions) (*skillreview.Runtime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || manager == nil || providers == nil || bus == nil || o.Database == nil || o.Database.assistant == nil || o.Database.assistant.turns == nil || o.Database.orchestrator == nil || o.Database.orchestrator.orchestrator == nil || o.Library == nil || o.Trust == nil || o.Home == "" || o.TempDir == "" {
		return nil, errors.New("SkillReview requires actual selected state, manager/providers/events, existing database turns/Orchestrator, library/trust and captured HOME/temp/roots")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	resolver, e := providerresolve.New(store, providers)
	if e != nil {
		return nil, e
	}
	return skillreview.NewRuntime(parent, skillreview.RuntimeOptions{Store: store, Reviews: skillrepo.NewReviews(store), Workspaces: workspaces.New(store), Roles: access.NewRoleChecker(store), Manager: manager, Turns: o.Database.assistant.turns, Orchestrator: o.Database.orchestrator.orchestrator, Registry: providers, Resolver: resolver, Library: o.Library, Trust: o.Trust, Events: bus, Home: o.Home, CodexHome: o.CodexHome, TempDir: o.TempDir, Roots: copySkillsReviewRoots(o.Roots)})
}
