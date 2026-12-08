package insights

import (
	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
	"testing"
	"time"
)

func run(id, key string) ActiveRun {
	return ActiveRun{RunID: id, ReportKey: key, ReportRevision: strptr("r0"), StartedAt: chronotime.Now()}
}
func TestSourceASecondRunForSamePeriodAttachesToLiveOne(t *testing.T) {
	var r ActiveRuns
	r.Register("/tmp/otto-a", run("s1", "daily:20261004_20261004"))
	a := r.Live("/tmp/otto-a", "daily:20261004_20261004", func(ActiveRun) bool { return true })
	if a == nil || a.RunID != "s1" {
		t.Fatal(a)
	}
	if r.Live("/tmp/otto-a", "weekly:20260928_20261004", func(ActiveRun) bool { return true }) != nil || r.Live("/tmp/otto-b", "daily:20261004_20261004", func(ActiveRun) bool { return true }) != nil {
		t.Fatal("cross period/dir")
	}
	if r.Live("/tmp/otto-a", "daily:20261004_20261004", func(ActiveRun) bool { return false }) != nil || len(r.AllLive("/tmp/otto-a", func(ActiveRun) bool { return true })) != 0 {
		t.Fatal("dead retained")
	}
}
func TestSourceActiveRunsListAndCancelAreScopedToInsightsDir(t *testing.T) {
	var r ActiveRuns
	r.Register("/tmp/otto-a", run("s1", "daily:1"))
	r.Register("/tmp/otto-a", run("s2", "weekly:1"))
	r.Register("/tmp/otto-b", run("s3", "daily:1"))
	a := r.AllLive("/tmp/otto-a", func(r ActiveRun) bool { return r.RunID != "s2" })
	if len(a) != 1 || a[0].RunID != "s1" {
		t.Fatal(a)
	}
	if r.RemoveRun("/tmp/otto-a", "s3") != nil {
		t.Fatal("canceled other dir")
	}
	v := r.RemoveRun("/tmp/otto-a", "s1")
	if v == nil || v.RunID != "s1" || len(r.AllLive("/tmp/otto-b", func(ActiveRun) bool { return true })) != 1 {
		t.Fatal(v)
	}
}
func TestSourcePendingReservationsAreRecognised(t *testing.T) {
	now := chronotime.Now()
	if age, ok := pendingAge(run("pending:x", "k"), now); !ok || age >= 120*time.Second {
		t.Fatal(age, ok)
	}
	if _, ok := pendingAge(run("01HSESSION", "k"), now); ok {
		t.Fatal("real pending")
	}
}
func TestSourceRunLivenessFollowsSessionNotClock(t *testing.T) {
	now := chronotime.Now()
	ago := func(d time.Duration) chronotime.Time {
		x, e := now.CheckedAdd(chronotime.DeltaFromDuration(-d))
		if e != nil {
			t.Fatal(e)
		}
		return x
	}
	recent, started, stale := ago(time.Minute), ago(40*time.Minute), ago(30*time.Minute)
	for _, s := range []sessionmodel.Status{sessionmodel.Working, sessionmodel.Running, sessionmodel.Idle} {
		last := recent
		if s == sessionmodel.Running {
			last = stale
		}
		if !sessionWorking(s, false, last, started, now) {
			t.Fatal(s)
		}
	}
	if sessionWorking(sessionmodel.Idle, false, stale, started, now) || sessionWorking(sessionmodel.Exited, false, recent, started, now) || sessionWorking(sessionmodel.Reconnectable, false, recent, started, now) || sessionWorking(sessionmodel.Working, true, recent, started, now) || sessionWorking(sessionmodel.Working, false, recent, ago(3*time.Hour), now) {
		t.Fatal("stalled/terminal/archived/hardcap alive")
	}
}
func TestSourcePeriodAttemptedBoundedNumberOfTimes(t *testing.T) {
	var a PeriodAttempts
	for i := 0; i < 3; i++ {
		if !a.Admit("daily:20261015_20261015") {
			t.Fatal(i)
		}
	}
	if a.Admit("daily:20261015_20261015") {
		t.Fatal("uncapped")
	}
	if !a.Admit("weekly:2026-10-05_2026-10-11") {
		t.Fatal("cross period")
	}
	a.RetainDue([]string{"daily:2026-10-16_2026-10-16"})
	if !a.Admit("daily:2026-10-16_2026-10-16") || len(a.attempts) != 1 {
		t.Fatal(a)
	}
}
