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

// Root review and serial opt-in execution only. This is ONE finite workload;
// it is never a subtest of admission and never retried automatically.
const finiteWatchdogScript = `
const blocks = [];
function pollClock(deadline) {
 for (let check=0; check<10000; check++) {
  if (Date.now()>=deadline) return true;
 }
 return false;
}
function waitFinite(ms) {
 const deadline=Date.now()+ms;
 for(let batch=0; batch<256; batch++) {
  if(pollClock(deadline)) return;
 }
 throw new Error('finite fixture clock budget exhausted');
}
waitFinite(600);
for(let i=0;i<540;i++) {
 const b=new Uint8Array(1024*1024);
 for(let p=0;p<b.length;p+=4096) b[p]=1;
 blocks.push(b);
 waitFinite(2);
}
console.log('finite watchdog allocation completed',blocks.length);
`

type watchdogObservation struct {
	PID         int            `json:"pid"`
	Samples     []preflightRSS `json:"samples"`
	Peak        uint64         `json:"post_wait_peak_bytes"`
	Joined      bool           `json:"joined_before_wait"`
	Reaped      bool           `json:"reaped"`
	SafetyAbort bool           `json:"independent_abort"`
	ExitCode    int            `json:"exit_code"`
	UserNS      int64          `json:"user_cpu_ns"`
	SystemNS    int64          `json:"system_cpu_ns"`
	SampleError string         `json:"sample_error"`
}

func TestCandidateSingleFiniteMemoryWatchdog(t *testing.T) {
	executable := explicitCandidateBinary(t, "OTTO_SCRIPT_CANDIDATE")
	finishSyntax := actualSyntaxSurvivor(t, executable)
	defer finishSyntax()
	runner, err := NewConfined(ConfinedOptions{Executable: executable, TemporaryDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var mu sync.Mutex
	record := watchdogObservation{ExitCode: -999}
	runner.runner.started = func(event runnerStarted) func() {
		mu.Lock()
		record.PID = event.pid
		mu.Unlock()
		stop := make(chan struct{})
		done := make(chan struct{})
		sampleCtx, stopSample := context.WithCancel(context.Background())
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
				qctx, qcancel := context.WithTimeout(sampleCtx, 100*time.Millisecond)
				q := exec.CommandContext(qctx, "/bin/ps", "-o", "rss=", "-p", strconv.Itoa(event.pid))
				q.Env = []string{}
				q.Dir = runner.runner.temporaryDirectory
				raw, qerr := q.Output()
				qcancel()
				if sampleCtx.Err() != nil {
					return
				}
				kib := uint64(0)
				if qerr == nil {
					kib, qerr = strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
					if kib > ^uint64(0)/1024 {
						qerr = fmt.Errorf("RSS overflow")
					}
				}
				mu.Lock()
				if qerr != nil {
					record.SampleError = qerr.Error()
					mu.Unlock()
					cancel()
					return
				}
				rss := kib * 1024
				record.Samples = append(record.Samples, preflightRSS{time.Since(event.at).Nanoseconds(), rss})
				if rss >= 544*1024*1024 {
					record.SafetyAbort = true
					mu.Unlock()
					cancel()
					return
				}
				mu.Unlock()
			}
		}()
		return func() {
			close(stop)
			stopSample()
			<-done
			mu.Lock()
			record.Joined = true
			mu.Unlock()
		}
	}
	runner.runner.reaped = func(event runnerReaped) {
		mu.Lock()
		defer mu.Unlock()
		record.Reaped = event.pid == record.PID && event.state != nil
		if event.state != nil {
			record.ExitCode = event.state.ExitCode()
			record.UserNS = event.state.UserTime().Nanoseconds()
			record.SystemNS = event.state.SystemTime().Nanoseconds()
			if usage, ok := event.state.SysUsage().(*syscall.Rusage); ok && usage.Maxrss > 0 {
				record.Peak = uint64(usage.Maxrss)
			}
		}
	}
	start := time.Now()
	outcome, hostErr := runner.Run(ctx, candidateProcessJob(finiteWatchdogScript))
	elapsed := time.Since(start)
	mu.Lock()
	snapshot := record
	mu.Unlock()
	raw, _ := json.Marshal(snapshot)
	// Only the small outcome/error and measurements are printed, no buffer bytes.
	t.Logf("single-memory-watchdog elapsed_ns=%d observation=%s outcome=%+v host_error=%v", elapsed.Nanoseconds(), raw, outcome, hostErr)
	if snapshot.SampleError != "" || snapshot.SafetyAbort || hostErr != nil {
		t.Fatal("source watchdog not certified: observation or independent safety stop", snapshot.SampleError, hostErr)
	}
	if !snapshot.Joined || !snapshot.Reaped || snapshot.ExitCode != 86 || snapshot.Peak < MemoryCap || snapshot.Peak > 576*1024*1024 || len(snapshot.Samples) < 2 {
		t.Fatal("source watchdog ownership/exit/peak proof failed", snapshot)
	}
	for _, sample := range snapshot.Samples {
		if sample.Bytes > 576*1024*1024 {
			t.Fatal("sampled review ceiling exceeded", sample.Bytes)
		}
	}
	assertFailedOutcome(t, outcome, "script stopped: it used more than 512 MiB of memory")
	assertReaped(t, snapshot.PID)
	if len(processSlots) != 0 {
		t.Fatal("watchdog slot retained")
	}
	runner.runner.started = nil
	runner.runner.reaped = nil
	assertActualCandidateHealthy(t, runner)
}
