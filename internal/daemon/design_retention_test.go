package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/designhall"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDesignRetentionCapturedRawEnvironmentMatchesSource(t *testing.T) {
	for _, c := range []struct {
		env         []string
		forced      *bool
		window, age int64
	}{{nil, nil, 600, 604800}, {[]string{"OTTO_DESIGN_AUTO_PRUNE= true ", "OTTO_DESIGN_PRUNE_WINDOW_SECS=+90", "OTTO_DESIGN_PRUNE_MIN_AGE_SECS=120"}, func() *bool { v := true; return &v }(), 90, 120}, {[]string{"OTTO_DESIGN_AUTO_PRUNE=0", "OTTO_DESIGN_AUTO_PRUNE=1"}, func() *bool { v := false; return &v }(), 600, 604800}, {[]string{"OTTO_DESIGN_AUTO_PRUNE=\xff", "OTTO_DESIGN_AUTO_PRUNE=1", "OTTO_DESIGN_PRUNE_WINDOW_SECS=0", "OTTO_DESIGN_PRUNE_MIN_AGE_SECS=9223372036854775808"}, nil, 600, 604800}} {
		got := captureDesignRetentionConfig(c.env)
		want := designhall.SchedulerConfig{Forced: c.forced, WindowSecs: c.window, MinAgeSecs: c.age}
		if got.WindowSecs != want.WindowSecs || got.MinAgeSecs != want.MinAgeSecs || (got.Forced == nil) != (want.Forced == nil) || got.Forced != nil && *got.Forced != *want.Forced {
			t.Fatal(got, want)
		}
	}
}

func retentionClockForTest(r *designRetention, limit int) (*time.Time, *[]time.Duration) {
	now := time.Unix(1000000, 0)
	waits := []time.Duration{}
	r.mono = func() time.Time { return now }
	r.now = func() chronotime.Time {
		at, e := chronotime.FromTime(now)
		if e != nil {
			panic(e)
		}
		return at
	}
	r.wait = func(ctx context.Context, d time.Duration) bool {
		waits = append(waits, d)
		if len(waits) > limit || ctx.Err() != nil {
			return false
		}
		now = now.Add(d)
		return true
	}
	return &now, &waits
}
func TestDesignRetentionSourceCadenceAndAtMostDaily(t *testing.T) {
	f := newDesignHallHostFixture(t)
	owner := f.compose(t, context.Background())
	r := newDesignRetention(owner.service, captureDesignRetentionConfig(nil))
	now, waits := retentionClockForTest(r, 30)
	r.setting = func(context.Context) (bool, error) { return true, nil }
	var last *chronotime.Time
	r.last = func() *chronotime.Time { return last }
	runs := []time.Time{}
	r.run = func(context.Context, designhall.SchedulerConfig) (designhall.PruneReport, error) {
		runs = append(runs, *now)
		at, _ := chronotime.FromTime(*now)
		last = &at
		return designhall.PruneReport{}, nil
	}
	r.loop(context.Background())
	if len(runs) != 2 || runs[0].Sub(time.Unix(1000000, 0)) != 600*time.Second || runs[1].Sub(runs[0]) != 86400*time.Second {
		t.Fatal(runs)
	}
	if (*waits)[0] != 600*time.Second || (*waits)[1] != 0 {
		t.Fatal(*waits)
	}
	for _, wait := range (*waits)[2:] {
		if wait != 3600*time.Second {
			t.Fatal("source hourly cadence changed", *waits)
		}
	}
}
func TestDesignRetentionSettingsFailureRetryAndForcedOverrides(t *testing.T) {
	f := newDesignHallHostFixture(t)
	owner := f.compose(t, context.Background())
	r := newDesignRetention(owner.service, captureDesignRetentionConfig(nil))
	_, _ = retentionClockForTest(r, 5)
	reads, runs := 0, 0
	r.last = func() *chronotime.Time { return nil }
	r.setting = func(context.Context) (bool, error) {
		reads++
		switch reads {
		case 1:
			return false, errors.New("private lookup failed")
		case 2, 4:
			return true, nil
		default:
			return false, nil
		}
	}
	r.run = func(context.Context, designhall.SchedulerConfig) (designhall.PruneReport, error) {
		runs++
		return designhall.PruneReport{}, errors.New("private prune failed")
	}
	r.loop(context.Background())
	if reads != 4 || runs != 2 {
		t.Fatal(reads, runs)
	}
	forced := newDesignRetention(owner.service, captureDesignRetentionConfig([]string{"OTTO_DESIGN_AUTO_PRUNE=1"}))
	retentionClockForTest(forced, 2)
	forced.last = func() *chronotime.Time { return nil }
	forced.setting = func(context.Context) (bool, error) { return false, errors.New("private setting failed") }
	calls := 0
	forced.run = func(context.Context, designhall.SchedulerConfig) (designhall.PruneReport, error) {
		calls++
		return designhall.PruneReport{}, nil
	}
	forced.loop(context.Background())
	if calls != 1 {
		t.Fatal("forced-on did not override failed/off setting", calls)
	}
	off := newDesignRetention(owner.service, captureDesignRetentionConfig([]string{"OTTO_DESIGN_AUTO_PRUNE=off"}))
	off.wait = func(context.Context, time.Duration) bool { t.Error("forced-off allocated a timer"); return false }
	var jobs sync.WaitGroup
	off.start(context.Background(), &jobs)
	jobs.Wait()
}
func TestDesignRetentionMissedTickUsesSourceDelayAndWallClockBoundaries(t *testing.T) {
	f := newDesignHallHostFixture(t)
	owner := f.compose(t, context.Background())
	r := newDesignRetention(owner.service, captureDesignRetentionConfig(nil))
	now, waits := retentionClockForTest(r, 3)
	r.setting = func(context.Context) (bool, error) { return true, nil }
	r.last = func() *chronotime.Time { return nil }
	runs := 0
	r.run = func(context.Context, designhall.SchedulerConfig) (designhall.PruneReport, error) {
		runs++
		if runs == 1 {
			*now = now.Add(7200 * time.Second)
		}
		return designhall.PruneReport{}, nil
	}
	r.loop(context.Background())
	if runs != 2 || !reflect.DeepEqual(*waits, []time.Duration{600 * time.Second, 0, 0, 3600 * time.Second}) {
		t.Fatal(runs, *waits)
	}
	wall := newDesignRetention(owner.service, captureDesignRetentionConfig(nil))
	retentionClockForTest(wall, 5)
	wall.setting = func(context.Context) (bool, error) { return true, nil }
	seconds := []int64{1000000, 996400, 1086399, 1086400}
	index := 0
	wall.now = func() chronotime.Time { at, _ := chronotime.FromUnix(seconds[index], 0); index++; return at }
	var last *chronotime.Time
	wall.last = func() *chronotime.Time { return last }
	count := 0
	wall.run = func(context.Context, designhall.SchedulerConfig) (designhall.PruneReport, error) {
		count++
		at, _ := chronotime.FromUnix(seconds[index-1], 0)
		last = &at
		return designhall.PruneReport{}, nil
	}
	wall.loop(context.Background())
	if count != 2 {
		t.Fatal("backward clock or exact daily boundary changed", count)
	}
}
func TestDesignRetentionOwnerCapturesEnvironmentAndCloseJoinsTimer(t *testing.T) {
	f := newDesignHallHostFixture(t)
	env := []string{"OTTO_DESIGN_AUTO_PRUNE=0"}
	r, e := composeDesignHall(context.Background(), f.store, f.tokens, f.policy, f.bus, env)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	env[0] = "OTTO_DESIGN_AUTO_PRUNE=1"
	r.startupImport = func(context.Context) {}
	var waits atomic.Int32
	r.retention.wait = func(context.Context, time.Duration) bool { waits.Add(1); return false }
	if e = r.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	<-r.startupDone
	if waits.Load() != 0 || r.retention.config.Forced == nil || *r.retention.config.Forced {
		t.Fatal("captured off value changed", waits.Load())
	}
	g := newDesignHallHostFixture(t)
	active, e := composeDesignHall(context.Background(), g.store, g.tokens, g.policy, g.bus, []string{})
	if e != nil {
		t.Fatal(e)
	}
	defer active.Close()
	active.startupImport = func(context.Context) {}
	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	active.retention.wait = func(ctx context.Context, d time.Duration) bool {
		if d != 600*time.Second {
			t.Error(d)
		}
		close(entered)
		<-ctx.Done()
		close(cancelled)
		<-release
		return false
	}
	if e = active.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- active.Close() }()
	<-cancelled
	select {
	case err := <-closed:
		t.Fatal("Close returned before timer callback joined", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("timer did not join")
	}
	if e = g.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
}
func TestDesignRetentionActualDomainRequiresOptInAndPreservesHead(t *testing.T) {
	f := newDesignHallHostFixture(t)
	owner := f.compose(t, context.Background())
	ctx := context.Background()
	actor, e := f.tokens.Authenticate(ctx, f.token)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := owner.service.CreateArtifact(ctx, designhall.CreateInput{WorkspaceID: f.workspace, Format: "html", Title: "Private history", Content: []byte("<p>named</p>"), Meta: json.RawMessage(`{}`), CreatedBy: actor.EffectiveUser.ID, Author: designhall.UserAuthor(actor.EffectiveUser.ID), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	a := saved.Artifact
	for i := 1; i <= 4; i++ {
		result, e := owner.service.CommitBytes(ctx, a, []byte(fmt.Sprintf("<p>%d</p>", i)), designhall.SaveOptions{Kind: "autosave", Author: designhall.UserAuthor(actor.EffectiveUser.ID), Provenance: json.RawMessage(`{}`), Validate: true, Change: "content"})
		if e != nil {
			t.Fatal(e)
		}
		a = result.Artifact
	}
	if _, e = f.store.Writer.ExecContext(ctx, "UPDATE design_versions SET created_at='2020-01-01T00:00:00Z' WHERE artifact_id=?", a.ID); e != nil {
		t.Fatal(e)
	}
	count := func() int {
		var n int
		if e := f.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM design_versions WHERE artifact_id=?", a.ID).Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	before := count()
	outside := filepath.Join(t.TempDir(), "unselected-profile")
	if e = os.WriteFile(outside, []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	off := newDesignRetention(owner.service, captureDesignRetentionConfig(nil))
	retentionClockForTest(off, 2)
	off.loop(ctx)
	if count() != before {
		t.Fatal("default-off pruned history")
	}
	on := newDesignRetention(owner.service, captureDesignRetentionConfig([]string{"OTTO_DESIGN_AUTO_PRUNE=yes"}))
	retentionClockForTest(on, 2)
	on.last = func() *chronotime.Time { return nil }
	on.loop(ctx)
	if count() >= before {
		t.Fatal("opt-in did not invoke real scheduled prune", before, count())
	}
	fresh, e := owner.service.Store().RequireArtifact(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, body, e := owner.service.HeadContent(ctx, fresh)
	if e != nil || !bytes.Equal(body, []byte("<p>4</p>")) {
		t.Fatal("head data changed", string(body), e)
	}
	data, e := os.ReadFile(outside)
	if e != nil || string(data) != "untouched" {
		t.Fatal("unselected profile changed", e)
	}
	if designhall.LastScheduledPrune() == nil {
		t.Fatal("actual scheduled run not recorded")
	}
}
