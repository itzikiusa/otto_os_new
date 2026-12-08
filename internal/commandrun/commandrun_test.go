package commandrun

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestMovedSourcePipeDrainAndVerificationRendering(t *testing.T) {
	out := Drain(bytes.NewReader(bytes.Repeat([]byte{'x'}, StreamBytes+100)))
	if out.Err != nil || len(out.Bytes) > StreamBytes+256 || !strings.HasSuffix(string(out.Bytes), "\n[100 bytes omitted]\n") {
		t.Fatal(len(out.Bytes), out.Err)
	}
	zero := 0
	result := verificationResult(Output{Code: &zero, Success: true, Stdout: []byte("ok"), Stderr: []byte("warn")}, nil, 1, time.Now())
	if !result.Success || result.ExitCode != 0 || result.Output != "ok\n--- stderr ---\nwarn" {
		t.Fatal(result)
	}
	result = verificationResult(Output{}, &Error{Stage: Timeout}, 17, time.Now())
	if result.Success || result.ExitCode != -1 || result.Output != "verification timed out after 17s" {
		t.Fatal(result)
	}
}
func TestVerificationCancelledBeforeSpawn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := Verify(ctx, t.TempDir(), "must-never-run", 10)
	if out.Success || out.ExitCode != -1 || out.Output != "verification cancelled" {
		t.Fatal(out)
	}
}

func TestSourceU64TimerBudgetDoesNotWrapOrShorten(t *testing.T) {
	const maxSeconds = uint64((1<<63 - 1) / int64(time.Second))
	duration, left := secondsChunk(^uint64(0))
	if duration != time.Duration(maxSeconds)*time.Second || left != ^uint64(0)-maxSeconds {
		t.Fatal(duration, left)
	}
	duration, left = secondsChunk(0)
	if duration != 0 || left != 0 {
		t.Fatal(duration, left)
	}
	duration, left = secondsChunk(600)
	if duration != 600*time.Second || left != 0 {
		t.Fatal(duration, left)
	}
}
