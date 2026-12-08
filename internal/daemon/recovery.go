package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/skillrepo"
	"otto/internal/swarmrepo"
)

// Called under the application's admitted startup lock. Source old-life scans
// finish before any resumed workflow or automatic producer can admit new work.
// Run settlement and Manager restore precede this phase during composition.
func (a *application) recoverBeforeBackground(ctx context.Context) error {
	if a.bootRecovered {
		return nil
	}
	warn := func(step string, err error) error {
		if err != nil {
			slog.WarnContext(ctx, step, "error", err)
		}
		return ctx.Err()
	}
	_, err := a.review.repo.FailRunning(ctx, "Interrupted by a daemon restart — re-run the review.")
	if e := warn("review recovery", err); e != nil {
		return e
	}
	_, err = a.review.repo.FailOrphanedAgents(ctx, "Interrupted by a daemon restart")
	if e := warn("review agent recovery", err); e != nil {
		return e
	}
	_, err = skillrepo.NewEvals(a.store).FailRunning(ctx, "Interrupted by a daemon restart — re-run the evaluation.")
	if e := warn("skill evaluation recovery", err); e != nil {
		return e
	}
	_, err = skillrepo.NewReviews(a.store).FailRunning(ctx)
	if e := warn("skill review recovery", err); e != nil {
		return e
	}
	// Vault Docs agent recovery remains a feature-port obligation.
	if err = a.personalAssistant.Recover(ctx); err != nil {
		return err
	}
	if err = a.apiClient.repo.RecoverInterruptedRuns(ctx); err != nil {
		return fmt.Errorf("API run recovery: %w", err)
	}
	if err = a.automation.RecoverGoals(ctx); err != nil {
		return err
	}
	if a.swarm != nil {
		if err = a.swarm.Recover(ctx); err != nil {
			return err
		}
	} else {
		swarmRepository := a.swarmRepo
		if swarmRepository == nil {
			swarmRepository = swarmrepo.New(a.store)
		}
		_, err = swarmRepository.FailRunning(ctx, "Interrupted by a daemon restart — the coordinator will re-run the task.")
		if e := warn("swarm recovery", err); e != nil {
			return e
		}
	}
	if err = a.automation.RecoverScheduled(ctx); err != nil {
		return err
	}
	if a.product != nil {
		if err = a.product.runtime.ReapOrphanedAgentsOnStartup(ctx); err != nil {
			return err
		}
	}
	// Workflow recovery belongs last: it may immediately launch drivers.
	_, _, err = a.workflows.service.Recover(ctx)
	if e := warn("workflow recovery", err); e != nil {
		return e
	}
	err = a.workflows.service.ResumeQueued(ctx)
	if e := warn("workflow queued recovery", err); e != nil {
		return e
	}
	a.bootRecovered = true
	return nil
}
