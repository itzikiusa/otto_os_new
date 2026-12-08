package skillreview

import (
	"context"
	"otto/internal/skillmodel"
	"path/filepath"
	"testing"
	"time"
)

// A genuine unknown-registry provider fails before native launch; a CLOSED
// actual orchestrator supplies the source error/fallback path. The private
// barrier fixes cancellation after fan-in and before the headless call.
func TestSourceUserCancelAfterFanInStillPublishesSummaryFallback(t *testing.T) {
	r, u, ws := runtimeFixture(t, nil)
	dir, _ := r.o.Library.SkillDir("fixture")
	write(t, filepath.Join(dir, "SKILL.md"), "fixture")
	entered, release := make(chan struct{}), make(chan struct{})
	r.beforeSummary = func() { close(entered); <-release }
	v, e := r.Start(context.Background(), u, ws.ID, skillmodel.StartSkillReviewReq{SkillName: "fixture", Providers: []string{"unknown-before-pty-review-fixture"}})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	select {
	case <-entered:
	case <-ctx.Done():
		close(release)
		t.Fatal("summary barrier not reached")
	}
	cancelled, e := r.Cancel(ctx, u, v.ID)
	if e != nil || cancelled.Status != "cancelled" {
		close(release)
		t.Fatal(cancelled.Status, e)
	}
	close(release)
	if e = r.Wait(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.o.Reviews.Get(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.Status != "cancelled" || got.Summary == nil || got.StaticReport == nil || got.Summary.Verdict != got.StaticReport.Verdict {
		t.Fatalf("source summary lost after cancellation: %+v", got)
	}
	if len(got.Agents) != 2 || got.Agents[1].Status != "error" {
		t.Fatalf("source fallback summarizer row %+v", got.Agents)
	}
}
