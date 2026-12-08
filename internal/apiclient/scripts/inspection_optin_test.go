//go:build scriptprocess && scriptinspection

package scripts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

type inspectionContext struct {
	PID    int    `json:"pid"`
	Arg    string `json:"arg"`
	Marker string `json:"marker"`
	Dev    uint64 `json:"dev"`
	Ino    uint64 `json:"ino"`
}

func inspectionJob(action string, pid int, arg, marker string, dev, ino uint64) Job {
	raw, _ := json.Marshal(inspectionContext{pid, hex.EncodeToString([]byte(arg)), hex.EncodeToString([]byte(marker)), dev, ino})
	return Job{Kind: "pre", Code: action, Context: raw}
}

type inspectionReply struct {
	record ownedInspection
	err    error
}

// Continuous readiness/metadata probe ONLY inside an owner's unreaped lifetime.
// The callback's stop cancels+joins the inspector's own normal Runner.Run before
// target Wait; no arbitrary stored PID may be inspected after reap.
func observeOwnedMetadata(owner *Runner, probe *Runner, image, marker string, dev, ino uint64, positive bool) (<-chan inspectionReply, func() bool) {
	reply := make(chan inspectionReply, 1)
	var mu sync.Mutex
	joined := false
	reaped := false
	validReap := false
	owner.started = func(event runnerStarted) func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				out, err := probe.Run(ctx, inspectionJob("inspect", event.pid, image, marker, dev, ino))
				if err != nil {
					reply <- inspectionReply{err: err}
					return
				}
				if out.Error != nil || len(out.Logs) != 1 {
					reply <- inspectionReply{err: fmt.Errorf("owned observer setup/process failure")}
					return
				}
				record, err := decodeOwnedInspection([]byte(out.Logs[0]), event.pid)
				if err != nil {
					reply <- inspectionReply{err: fmt.Errorf("owned observer metadata/setup failure")}
					return
				}
				if record.ImageMatch && (!positive || record.EnvMarker && record.SentinelFDs > 0) {
					reply <- inspectionReply{record: record}
					return
				}
				select {
				case <-ctx.Done():
					reply <- inspectionReply{err: ctx.Err()}
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		}()
		return func() { cancel(); <-done; mu.Lock(); joined = true; mu.Unlock() }
	}
	owner.reaped = func(event runnerReaped) {
		mu.Lock()
		defer mu.Unlock()
		reaped = true
		validReap = joined && event.state != nil
	}
	return reply, func() bool { mu.Lock(); defer mu.Unlock(); return joined && reaped && validReap }
}
func awaitOwnedMetadata(t *testing.T, replies <-chan inspectionReply) ownedInspection {
	t.Helper()
	select {
	case reply := <-replies:
		if reply.err != nil {
			t.Fatal(reply.err)
		}
		return reply.record
	case <-time.After(3 * time.Second):
		t.Fatal("bounded owned observation did not complete")
		return ownedInspection{}
	}
}
func TestCandidateActualOwnedEnvironmentAndSentinelFD(t *testing.T) {
	probePath := explicitCandidateBinary(t, "OTTO_SCRIPT_INSPECTOR")
	candidate := explicitCandidateBinary(t, "OTTO_SCRIPT_CANDIDATE")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sentinel, err := os.CreateTemp(root, "owned-sentinel-")
	if err != nil {
		t.Fatal(err)
	}
	defer sentinel.Close()
	stat, err := sentinel.Stat()
	if err != nil {
		t.Fatal(err)
	}
	info, ok := stat.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("Darwin sentinel metadata missing")
	}
	dev, ino := uint64(uint32(info.Dev)), uint64(info.Ino)
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	marker := "OTTO_SCRIPT_TEST_MARKER=" + hex.EncodeToString(nonce[:])
	t.Setenv("OTTO_SCRIPT_TEST_MARKER", hex.EncodeToString(nonce[:]))
	probe, err := New(Options{Executable: probePath, Arguments: []string{"--owned-observe"}, TemporaryDirectory: root})
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	probe.timeout = time.Second
	// Same existing Runner owns a fixed self-exec positive control. Its same PID
	// really has the marker and inherited sentinel; no observer stub or own Wait.
	positive, err := New(Options{Executable: probePath, Arguments: []string{"--owned-observe"}, TemporaryDirectory: root})
	if err != nil {
		t.Fatal(err)
	}
	defer positive.Close()
	positiveReply, positiveJoined := observeOwnedMetadata(positive, probe, probePath, marker, dev, ino, true)
	positiveCtx, cancelPositive := context.WithCancel(context.Background())
	defer cancelPositive()
	positiveDone := make(chan error, 1)
	go func() {
		_, err := positive.Run(positiveCtx, inspectionJob("positive", 0, sentinel.Name(), marker, dev, ino))
		positiveDone <- err
	}()
	observed := awaitOwnedMetadata(t, positiveReply)
	if !observed.EnvMarker || observed.SentinelFDs < 1 {
		t.Fatal("positive observer control did not see synthetic marker+FD")
	}
	cancelPositive()
	select {
	case err := <-positiveDone:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("positive control did not reap")
	}
	assertReaped(t, observed.PID)
	if !positiveJoined() {
		t.Fatal("positive inspector not joined before sole Wait")
	}
	// Actual VM receives original sanitized Env/ExtraFiles. No source limit/global
	// or caller-controlled launcher addition; the parent marker+open FD stay live.
	actual, err := NewConfined(ConfinedOptions{Executable: candidate, TemporaryDirectory: root})
	if err != nil {
		t.Fatal(err)
	}
	defer actual.Close()
	actualReply, actualJoined := observeOwnedMetadata(actual.runner, probe, candidate, marker, dev, ino, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := actual.Run(ctx, candidateProcessJob(finiteBusyScript)); done <- err }()
	actualRecord := awaitOwnedMetadata(t, actualReply)
	if actualRecord.EnvMarker || actualRecord.SentinelFDs != 0 {
		t.Fatal("actual child inherited synthetic parent environment or descriptor")
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("actual inspected child not reaped")
	}
	assertReaped(t, actualRecord.PID)
	if !actualJoined() {
		t.Fatal("actual inspector not joined before sole Wait")
	}
	t.Logf("owned-inspection positive_pid=%d actual_pid=%d positive_marker=%t positive_sentinel_fds=%d actual_marker=%t actual_sentinel_fds=%d actual_fd_count=%d", observed.PID, actualRecord.PID, observed.EnvMarker, observed.SentinelFDs, actualRecord.EnvMarker, actualRecord.SentinelFDs, actualRecord.FDCount)
	actual.runner.started = nil
	actual.runner.reaped = nil
	assertActualCandidateHealthy(t, actual)
}
