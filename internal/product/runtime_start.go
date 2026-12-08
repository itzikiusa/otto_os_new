package product

import (
	"context"
	"log/slog"
	"otto/internal/auth"
)

// These source HTTP launch seams reserve the SAME Runtime worker ownership
// before returning Accepted. The synchronous Run* APIs retain their existing
// caller-join behavior and share the exact same business run bodies.
func (r *Runtime) StartRewrite(ctx context.Context, req RewriteRequest) error {
	req.Model = copyPublicationString(req.Model)
	req.Focus = copyPublicationString(req.Focus)
	_, e := startStudio(r.tasks, func(work context.Context) (struct{}, error) {
		r.runRewrite(auth.CarryRequestCredential(ctx, work), req)
		return struct{}{}, nil
	})
	return e
}
func (r *Runtime) StartGenerateTests(ctx context.Context, req TestGenerationRequest) error {
	req.Model = copyPublicationString(req.Model)
	req.Focus = copyPublicationString(req.Focus)
	_, e := startStudio(r.tasks, func(work context.Context) (struct{}, error) {
		r.runGenerateTests(auth.CarryRequestCredential(ctx, work), req)
		return struct{}{}, nil
	})
	return e
}
func (r *Runtime) StartGeneratePlan(ctx context.Context, req PlanRequest) error {
	req.Model = copyPublicationString(req.Model)
	req.Focus = copyPublicationString(req.Focus)
	req.Providers = append([]string(nil), req.Providers...)
	_, e := startStudio(r.tasks, func(work context.Context) (struct{}, error) {
		r.runGeneratePlan(auth.CarryRequestCredential(ctx, work), req)
		return struct{}{}, nil
	})
	return e
}
func (r *Runtime) StartAnalysis(ctx context.Context, req AnalysisRequest) error {
	req.Focus = copyPublicationString(req.Focus)
	req.Specs = append([]AgentSpec(nil), req.Specs...)
	for i := range req.Specs {
		req.Specs[i].Model = copyPublicationString(req.Specs[i].Model)
	}
	_, e := startProductSupervised(r.tasks, func(work context.Context) { r.runAnalysis(auth.CarryRequestCredential(ctx, work), req) }, func(work context.Context) {
		repo := r.options.Service.repo
		if row, e := repo.GetAnalysis(work, req.AnalysisID); e == nil && row.Status == "running" {
			message := "the analysis runner crashed — check the daemon log"
			_ = repo.SetAnalysisStatus(work, req.AnalysisID, "error", &message, true)
		}
	})
	return e
}

// startProductSupervised is the source spawn_supervised primitive under the
// existing owner. Its crash hook completes before the accepted worker releases
// admission. Runtime owner cancellation corresponds to an aborted source task;
// finalization uses the still-borrowed store before root may close it.
func startProductSupervised(owner *studioTasks, run, onCrash func(context.Context)) (<-chan studioResult[struct{}], error) {
	return startStudio(owner, func(ctx context.Context) (struct{}, error) {
		defer func() {
			if p := recover(); p != nil {
				slog.Error("product: analysis runner died")
				onCrash(context.WithoutCancel(ctx))
				panic(p)
			}
			if ctx.Err() != nil {
				slog.Error("product: analysis runner cancelled")
				onCrash(context.WithoutCancel(ctx))
			}
		}()
		run(ctx)
		return struct{}{}, nil
	})
}
