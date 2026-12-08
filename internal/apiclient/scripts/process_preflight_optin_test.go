//go:build scriptprocess

package scripts

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Phase A only: finite <=24MiB typed buffers, never near512MiB. The source VM,
// context, globals, output and actual10s owner timeout are unchanged.
const finiteLowMemoryScript = `
const blocks = [];
// Boa0.22 counts loop iterations per call frame. Each bounded poll uses a
// fresh frame; no frame accumulates a million timing-loop iterations.
function pollClock(deadline) {
  for (let check = 0; check < 10000; check++) {
    if (Date.now() >= deadline) return true;
  }
  return false;
}
function waitFinite(ms) {
  const deadline = Date.now() + ms;
  for (let batch = 0; batch < 256; batch++) {
    if (pollClock(deadline)) return;
  }
  throw new Error('finite fixture clock budget exhausted');
}
waitFinite(600);
for (let i = 0; i < 24; i++) {
  const b = new Uint8Array(1024 * 1024);
  for (let p = 0; p < b.length; p += 4096) b[p] = 1;
  blocks.push(b);
  waitFinite(20);
}
console.log('finite allocation completed', blocks.length);
`

type preflightRSS struct {
	AtNS  int64  `json:"at_ns"`
	Bytes uint64 `json:"rss_bytes"`
}
type preflightCapture struct {
	mu        sync.Mutex
	pid       int
	samples   []preflightRSS
	threshold uint64
	triggered bool
	err       error
	joined    bool
	reaped    bool
	peak      uint64
}

func TestCandidateLowMemoryIndependentRSSPreflight(t *testing.T) {
	executable := explicitCandidateBinary(t, "OTTO_SCRIPT_CANDIDATE")
	runner, err := NewConfined(ConfinedOptions{Executable: executable, TemporaryDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	capture := &preflightCapture{}
	runner.runner.started = func(event runnerStarted) func() {
		capture.mu.Lock()
		capture.pid = event.pid
		capture.mu.Unlock()
		stop := make(chan struct{})
		done := make(chan struct{})
		samplerCtx, stopSampler := context.WithCancel(context.Background())
		go func() {
			defer close(done)
			ticker := time.NewTicker(20 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ticker.C:
				}
				queryCtx, queryCancel := context.WithTimeout(samplerCtx, 100*time.Millisecond)
				// Only the observer-owned still-unreaped PID is inspected. No command/env
				// listing; Output waits/reaps this short-lived instrumentation process.
				query := exec.CommandContext(queryCtx, "/bin/ps", "-o", "rss=", "-p", strconv.Itoa(event.pid))
				query.Env = []string{}
				query.Dir = runner.runner.temporaryDirectory
				raw, queryErr := query.Output()
				queryCancel()
				if samplerCtx.Err() != nil {
					return
				}
				bytes := uint64(0)
				if queryErr == nil {
					var kib uint64
					kib, queryErr = strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
					if kib > ^uint64(0)/1024 {
						queryErr = fmt.Errorf("RSS units overflow")
					}
					bytes = kib * 1024
				}
				capture.mu.Lock()
				if queryErr != nil {
					capture.err = fmt.Errorf("owned RSS sample failed: %w", queryErr)
					capture.mu.Unlock()
					cancel()
					return
				}
				elapsed := time.Since(event.at)
				capture.samples = append(capture.samples, preflightRSS{elapsed.Nanoseconds(), bytes})
				if bytes > 64*1024*1024 {
					capture.err = fmt.Errorf("low-memory review ceiling exceeded: %d", bytes)
					capture.mu.Unlock()
					cancel()
					return
				}
				if elapsed >= 250*time.Millisecond && capture.threshold == 0 {
					if bytes == 0 || bytes > 32*1024*1024 {
						capture.err = fmt.Errorf("invalid warmed baseline: %d", bytes)
						capture.mu.Unlock()
						cancel()
						return
					}
					capture.threshold = bytes + 8*1024*1024
				}
				if capture.threshold != 0 && bytes >= capture.threshold {
					capture.triggered = true
					capture.mu.Unlock()
					cancel()
					return
				}
				capture.mu.Unlock()
			}
		}()
		return func() {
			close(stop)
			stopSampler()
			<-done
			capture.mu.Lock()
			capture.joined = true
			capture.mu.Unlock()
		}
	}
	runner.runner.reaped = func(event runnerReaped) {
		capture.mu.Lock()
		defer capture.mu.Unlock()
		if !capture.joined {
			capture.err = fmt.Errorf("child reaped before RSS sampler joined")
		}
		capture.reaped = true
		if event.pid != capture.pid || event.state == nil {
			capture.err = fmt.Errorf("owned reap identity/state missing")
			return
		}
		usage, ok := event.state.SysUsage().(*syscall.Rusage)
		if !ok || usage.Maxrss <= 0 {
			capture.err = fmt.Errorf("post-Wait Darwin peak rusage missing")
			return
		}
		capture.peak = uint64(usage.Maxrss)
	}
	outcome, runErr := runner.Run(ctx, Job{Kind: "pre", Code: finiteLowMemoryScript, Context: json.RawMessage(`{"vars":{},"req":{"method":"GET","url":"https://synthetic.invalid","headers":[],"body":""}}`)})
	capture.mu.Lock()
	defer capture.mu.Unlock()
	hostError := ""
	if runErr != nil {
		hostError = runErr.Error()
	}
	record, _ := json.Marshal(struct {
		PID                       int    `json:"pid"`
		Threshold                 uint64 `json:"threshold_bytes"`
		Peak                      uint64 `json:"post_wait_peak_bytes"`
		Triggered, Joined, Reaped bool
		Samples                   []preflightRSS
		Outcome                   Outcome `json:"outcome"`
		HostError                 string  `json:"host_error"`
	}{capture.pid, capture.threshold, capture.peak, capture.triggered, capture.joined, capture.reaped, capture.samples, outcome, hostError})
	t.Logf("low-memory-preflight %s", record)
	if capture.err != nil {
		t.Fatal(capture.err)
	}
	if runErr != context.Canceled || !capture.triggered || !capture.joined || !capture.reaped || capture.threshold == 0 || len(capture.samples) < 2 {
		t.Fatalf("independent safety abort not proven: %v %+v", runErr, capture)
	}
	if capture.peak > 64*1024*1024 {
		t.Fatalf("low-memory peak exceeded64MiB: %d", capture.peak)
	}
	assertReaped(t, capture.pid)
	if len(processSlots) != 0 {
		t.Fatal("slot not released after joined sampler and sole Wait")
	}
	// A fresh real VM succeeds after the safety abort; never count this context
	// cancellation as source watchdog/OOM86 certification.
	runner.runner.started = nil
	runner.runner.reaped = nil
	capture.mu.Unlock()
	next, nextErr := runner.Run(context.Background(), Job{Kind: "pre", Code: "console.log('after preflight')", Context: json.RawMessage(`{"vars":{},"req":{"method":"GET","url":"https://synthetic.invalid","headers":[],"body":""}}`)})
	capture.mu.Lock()
	if nextErr != nil || next.Error != nil || len(next.Logs) != 1 || next.Logs[0] != "after preflight" {
		t.Fatal("next actual VM failed", next, nextErr)
	}
}
