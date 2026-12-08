package improve

import "context"

// RunForNarrative is the source engine entry point for trusted hosts. Targets
// narrow discovery only; runNarrativeBody retains the configured write allowlist.
// The actual Engine admission makes Close cancel/join an accepted invocation.
func (e *Engine) RunForNarrative(ctx context.Context, workspace, title, narrative string, targets []string, trigger Trigger) (string, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	row, err := e.repo.createRunForTrigger(ctx, workspace, trigger)
	if err != nil {
		return "", err
	}
	_, err = e.runNarrativeBody(ctx, row.ID, workspace, title, narrative, append([]string(nil), targets...))
	if err = e.settleUnfinished(ctx, workspace, row.ID, err); err != nil {
		return "", err
	}
	return row.ID, nil
}
