package agentrun

import (
	"context"
	"os"
	"otto/internal/core"
	"otto/internal/transcript"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSourceExactBashClockPing(t *testing.T) {
	idle := srcLines(srcBackground("2026-09-14T14:39:39Z", "b1", "npm run dev"), srcEnd("2026-09-14T14:53:42Z", "Step complete."))
	scan := transcript.ScanClaude(idle)
	var clock OracleClock
	now := time.Now()
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}); v.Phase.Kind != PhaseBashLinger || v.Phase.Pending != 1 {
		t.Fatal(v)
	}
	open := idle + srcLines(srcUser("2026-09-14T14:57:48Z", "the agent did not get your done"), srcTool("2026-09-14T14:57:56Z"))
	scan = transcript.ScanClaude(open)
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(4*time.Minute), OracleOptions{}); v.Phase != (Phase{Kind: PhaseHandoffWrittenWaiting, Pending: 1}) {
		t.Fatal(v)
	}
	if clock.BashOnlySince == nil || !clock.BashOnlySince.Equal(now) {
		t.Fatal(clock)
	}
	scan = transcript.ScanClaude(open + srcLines(srcEnd("2026-09-14T14:58:07Z", "The step is done and re-signalled.")))
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(5*time.Minute), OracleOptions{}); v.Phase.Kind != PhaseBashLinger || v.Phase.Pending != 1 {
		t.Fatal(v)
	}
	if clock.BashOnlySince == nil || !clock.BashOnlySince.Equal(now) {
		t.Fatal(clock)
	}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(BashLingerCap+time.Second), OracleOptions{}); v.Kind != VerdictComplete || v.Text != "handoff" || v.Via != BashLingerComplete {
		t.Fatal(v)
	}
}
func TestSourceExactIdleMessageAndChildAnchors(t *testing.T) {
	text := srcLines(srcEnd("2026-09-12T08:16:42Z", "done"))
	scan := transcript.ScanClaude(text)
	var clock OracleClock
	now := time.Now()
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, OracleOptions{}); v.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(v)
	}
	plus := transcript.ScanClaude(text + srcLines(`{"type":"attachment","timestamp":"2026-09-12T08:16:50Z","content":"x"}`))
	if !reflect.DeepEqual(plus.LastMessageAt, scan.LastMessageAt) {
		t.Fatal(plus)
	}
	if v := Verdict("claude", &plus, nil, str("handoff"), &clock, now.Add(IdleConfirm), OracleOptions{}); v.Kind != VerdictComplete || v.Text != "handoff" || v.Via != HandoffAndIdleTurn {
		t.Fatal(v)
	}
	clock = OracleClock{}
	stamp := time.Unix(1000, 0)
	opts := OracleOptions{SubagentMovedAt: &stamp}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now, opts); v.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(v)
	}
	stamp = time.Unix(1010, 0)
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(IdleConfirm), opts); v.Phase.Kind != PhaseIdleConfirming {
		t.Fatal(v)
	}
	if v := Verdict("claude", &scan, nil, str("handoff"), &clock, now.Add(2*IdleConfirm), opts); v.Kind != VerdictComplete || v.Via != HandoffAndIdleTurn {
		t.Fatal(v)
	}
}
func TestSourceExactProgressStampAllBranches(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.jsonl")
	srcWrite(t, main, "{}")
	if ProgressStamp(main, nil, nil) == nil {
		t.Fatal("main ignored")
	}
	mainInfo, e := os.Stat(main)
	if e != nil {
		t.Fatal(e)
	}
	subs, tasks := filepath.Join(dir, "subagents"), filepath.Join(dir, "tasks")
	for _, d := range []string{subs, tasks} {
		if e := os.MkdirAll(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	child, out := filepath.Join(subs, "agent-aa.jsonl"), filepath.Join(tasks, "b5gvqf675.output")
	srcWrite(t, child, "{}")
	srcWrite(t, out, "listening on :5173")
	ci, e := os.Stat(child)
	if e != nil {
		t.Fatal(e)
	}
	oi, e := os.Stat(out)
	if e != nil {
		t.Fatal(e)
	}
	want := mainInfo.ModTime()
	for _, v := range []time.Time{ci.ModTime(), oi.ModTime()} {
		if v.After(want) {
			want = v
		}
	}
	stamp := ProgressStamp(main, &subs, &tasks)
	if stamp == nil || !stamp.Equal(want) {
		t.Fatal(stamp, want)
	}
	if stamp.Before(mainInfo.ModTime()) {
		t.Fatal(stamp)
	}
	srcWrite(t, filepath.Join(subs, "agent-aa.meta.json"), "{}")
	if later := ProgressStamp(main, &subs, &tasks); later == nil || !later.Equal(*stamp) {
		t.Fatal(later, stamp)
	}
	missing := filepath.Join(dir, "nope")
	if ProgressStamp(main, &missing, nil) == nil {
		t.Fatal("missing dir lost main")
	}
	if ProgressStamp(filepath.Join(dir, "gone.jsonl"), nil, nil) != nil {
		t.Fatal("fabricated missing")
	}
}
func TestSourceExactLeaseIdentityCancellationAndRelease(t *testing.T) {
	id, other := core.NewID(), core.NewID()
	release, e := acquireSessionLease(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	turnLeases.Lock()
	entry := turnLeases.entries[id]
	turnLeases.Unlock()
	for i := 0; i < 2; i++ {
		ctx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
		next, e := acquireSessionLease(ctx, id)
		stop()
		if e == nil {
			next()
			t.Fatal("canceled admission released predecessor")
		}
		turnLeases.Lock()
		again := turnLeases.entries[id]
		turnLeases.Unlock()
		if again != entry {
			t.Fatal("same session allocated another lock")
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	independent, e := acquireSessionLease(ctx, other)
	if e != nil {
		t.Fatal("unrelated session blocked", e)
	}
	independent()
	release()
	ctx2, stop2 := context.WithTimeout(context.Background(), time.Second)
	defer stop2()
	next, e := acquireSessionLease(ctx2, id)
	if e != nil {
		t.Fatal("successor blocked after release", e)
	}
	next()
	turnLeases.Lock()
	_, exists := turnLeases.entries[id]
	turnLeases.Unlock()
	if exists {
		t.Fatal("released lease not pruned")
	}
}
func TestSourceExactTwoChildHandoffAndNonNative(t *testing.T) {
	scan := transcript.ScanClaude(srcLines(srcLaunch("2026-09-12T08:07:17Z", "aa", "Sweep"), srcLaunch("2026-09-12T08:07:18Z", "ab", "Sweep"), srcTool("2026-09-12T08:08:00Z")))
	var clock OracleClock
	now := time.Now()
	if v := Verdict("claude", &scan, nil, str("handoff text"), &clock, now, OracleOptions{}); v.Kind != VerdictWorking || v.Phase != (Phase{Kind: PhaseHandoffWrittenWaiting, Pending: 2}) {
		t.Fatal(v)
	}
	if v := Verdict("claude", &scan, nil, str("handoff text"), &clock, now.Add(HandoffLingerCap+time.Second), OracleOptions{}); v.Kind != VerdictComplete || v.Text != "handoff text" || v.Via != HandoffLingerComplete {
		t.Fatal(v)
	}
	clock = OracleClock{}
	if v := Verdict("agy", nil, nil, str(" reply "), &clock, now, OracleOptions{}); v.Kind != VerdictComplete || v.Text != "reply" || v.Via != HandoffAndIdleTurn {
		t.Fatal(v)
	}
	if v := Verdict("agy", nil, nil, nil, &clock, now, OracleOptions{}); v.Kind != VerdictWorking || v.Phase.Kind != PhaseWorking {
		t.Fatal(v)
	}
}
