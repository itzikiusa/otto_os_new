package daemon

import (
	"context"
	"errors"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skilleval"
	"otto/internal/skillevalscore"
	"otto/internal/skillrepo"
	"otto/internal/sourcetemp"
	"otto/internal/state"
	"otto/internal/transcript"
)

// Host inputs are captured once. Home is the trusted launch fallback; the raw
// optional ProviderHome retains absence and an explicitly empty HOME separately.
// Neither a workspace path fence nor an additional budget permission is source.
type skillsEvalHostOptions struct {
	Database                  *databaseRuntime
	Library                   *contextengine.Library
	Trust                     *sessionmanager.TrustStore
	Proof                     *proof.Service
	Git                       daemonGitStore
	GitOptions                daemonGitOptions
	Home, TempDir, ScratchDir string
	Roots                     transcript.RootsEnv
	ProviderHome              *string
	TempRoots                 *sourcetemp.Roots
}
type skillsEvalRuntime struct {
	runtime  *skilleval.Runtime
	scoring  *skillevalscore.Service
	evals    *skillrepo.EvalsRepo
	golden   *skillrepo.GoldenTasksRepo
	matrices *skillrepo.MatricesRepo
}

func copySkillsEvalOptions(o skillsEvalHostOptions) skillsEvalHostOptions {
	if o.ProviderHome != nil {
		home := *o.ProviderHome
		o.ProviderHome = &home
	}
	if o.TempRoots != nil {
		roots := *o.TempRoots
		o.TempRoots = &roots
	}
	o.Roots = copySkillsReviewRoots(o.Roots)
	if o.GitOptions.Environment != nil {
		o.GitOptions.Environment = append([]string{}, o.GitOptions.Environment...)
	}
	return o
}

// composeSkillsEval is inert. It creates only real same-state repositories,
// provider resolver and scorer, borrowing the selected actual DB turn service,
// Orchestrator, Manager/registry, Proof, Git, Library, Trust and event bus.
func composeSkillsEval(parent context.Context, store *state.Store, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, o skillsEvalHostOptions) (*skillsEvalRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || manager == nil || providers == nil || bus == nil || o.Database == nil || o.Database.assistant == nil || o.Database.assistant.turns == nil || o.Database.orchestrator == nil || o.Database.orchestrator.orchestrator == nil || o.Library == nil || o.Trust == nil || o.Proof == nil || o.Proof.Repository() == nil || !o.Proof.UsesStore(store) || !o.Proof.UsesEvents(bus) || o.Git == nil || !o.Git.UsesStore(store) || o.Home == "" || (o.TempRoots == nil && o.TempDir == "") {
		return nil, errors.New("Skill Eval requires actual selected state, shared DB turns/Orchestrator, Manager/providers/events, Proof/Git/library/trust and captured home/temp/roots")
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
	o = copySkillsEvalOptions(o)
	resolver, e := providerresolve.New(store, providers)
	if e != nil {
		return nil, e
	}
	owner := &skillsEvalRuntime{evals: skillrepo.NewEvals(store), golden: skillrepo.NewGoldenTasks(store), matrices: skillrepo.NewMatrices(store)}
	owner.scoring, e = skillevalscore.New(newDaemonSkillEvalScoreOptions(store, owner.evals, bus, o))
	if e != nil {
		return nil, e
	}
	owner.runtime, e = skilleval.NewRuntime(parent, newDaemonSkillEvalRuntimeOptions(store, owner, manager, providers, resolver, bus, o))
	if e != nil {
		return nil, e
	}
	return owner, nil
}

// Close retains the concrete scorer and all borrowed references while Eval
// cancels/joins. A deadline is not permission to release the borrowers. The
// scorer owns no workers/resources and intentionally has no invented Close.
// Root must successfully join HTTP first, then this owner, then its borrowers.
func (r *skillsEvalRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("Skill Eval close requires lifetime")
	}
	if r.runtime == nil {
		return errors.New("Skill Eval owner lacks actual runtime")
	}
	return r.runtime.Close(ctx)
}
