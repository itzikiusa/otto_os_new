//go:build scriptprocess

package scripts

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Finite, low-memory clock work. Each poll gets a new frame; neither the
// 10000-check poll nor the100000-batch frame reaches source1M frame bound.
// The script can finish normally after60s; the real owner must stop it at10s.
const finiteBusyScript = `
function pollClock(deadline) {
 for(let n=0;n<10000;n++){if(Date.now()>=deadline)return true;}
 return false;
}
function finiteWork(){
 const deadline=Date.now()+60000;
 for(let batch=0;batch<100000;batch++){if(pollClock(deadline))return;}
 throw new Error('finite work budget exhausted');
}
finiteWork();
console.log('finite work completed');
`

func candidateProcessJob(code string) Job {
	return Job{Kind: "pre", Code: code, Context: json.RawMessage(`{"vars":{},"req":{"method":"GET","url":"https://synthetic.invalid","headers":[],"body":""}}`)}
}
func actualProcessRunner(t *testing.T) *ConfinedRunner {
	t.Helper()
	runner, err := NewConfined(ConfinedOptions{Executable: explicitCandidateBinary(t, "OTTO_SCRIPT_CANDIDATE"), TemporaryDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runner.Close(); err != nil {
			t.Error(err)
		}
	})
	return runner
}
func assertFailedOutcome(t *testing.T, out Outcome, message string) {
	t.Helper()
	want := failed(message)
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("exact source failure/defaults mismatch: got=%+v want=%+v", out, want)
	}
}
func assertActualCandidateHealthy(t *testing.T, r *ConfinedRunner) {
	t.Helper()
	out, err := r.Run(context.Background(), candidateProcessJob("console.log('after process gate')"))
	if err != nil || out.Error != nil || len(out.Logs) != 1 || out.Logs[0] != "after process gate" {
		t.Fatal("next fresh actual child failed", out, err)
	}
}
func recordCandidateLifetime(t *testing.T, r *ConfinedRunner) (<-chan int, func()) {
	t.Helper()
	started := make(chan int, 8)
	var mu sync.Mutex
	pids := []int{}
	reaped := map[int]bool{}
	r.runner.started = func(e runnerStarted) func() {
		mu.Lock()
		pids = append(pids, e.pid)
		mu.Unlock()
		started <- e.pid
		return nil
	}
	r.runner.reaped = func(e runnerReaped) { mu.Lock(); reaped[e.pid] = e.state != nil; mu.Unlock() }
	return started, func() {
		mu.Lock()
		defer mu.Unlock()
		for _, pid := range pids {
			if !reaped[pid] {
				t.Error("missing actual sole-Wait reap", pid)
			}
			assertReaped(t, pid)
		}
		if len(processSlots) != 0 {
			t.Error("actual slots retained", len(processSlots))
		}
	}
}
func awaitActualStart(t *testing.T, starts <-chan int) int {
	t.Helper()
	select {
	case pid := <-starts:
		return pid
	case <-time.After(3 * time.Second):
		t.Fatal("actual candidate did not start")
		return 0
	}
}

func TestCandidateActualWallTimeout(t *testing.T) {
	r := actualProcessRunner(t)
	_, check := recordCandidateLifetime(t, r)
	start := time.Now()
	out, err := r.Run(context.Background(), candidateProcessJob(finiteBusyScript))
	elapsed := time.Since(start)
	t.Logf("actual-wall elapsed_ns=%d host_error=%v outcome=%+v", elapsed.Nanoseconds(), err, out)
	if err != nil {
		t.Fatal(err)
	}
	assertFailedOutcome(t, out, "script timed out after 10 s and was stopped")
	if elapsed < Timeout || elapsed > Timeout+3*time.Second {
		t.Fatal("actual wall bound", elapsed)
	}
	check()
	r.runner.started = nil
	r.runner.reaped = nil
	assertActualCandidateHealthy(t, r)
}
func TestCandidateActualOwnerSignalCrash(t *testing.T) {
	r := actualProcessRunner(t)
	pid := 0
	reaped := false
	r.runner.started = func(e runnerStarted) func() {
		pid = e.pid
		done := make(chan struct{})
		go func() {
			defer close(done)
			time.Sleep(100 * time.Millisecond)
			if err := syscall.Kill(-e.pid, syscall.SIGKILL); err != nil {
				t.Error("owned pre-Wait crash injection", err)
			}
		}()
		// Sole Wait cannot run until this owner-held injection has joined. Even an
		// early VM exit remains unreaped, preventing PID reuse during the signal.
		return func() { <-done }
	}
	r.runner.reaped = func(e runnerReaped) { reaped = e.pid == pid && e.state != nil }
	out, err := r.Run(context.Background(), candidateProcessJob(finiteBusyScript))
	if err != nil {
		t.Fatal(err)
	}
	assertFailedOutcome(t, out, "script runner failed (signal: 9 (SIGKILL)) — the script may have exhausted memory")
	if !reaped {
		t.Fatal("crash did not reap owned child")
	}
	assertReaped(t, pid)
	r.runner.started = nil
	r.runner.reaped = nil
	assertActualCandidateHealthy(t, r)
}
func TestCandidateActualCancelAndClose(t *testing.T) {
	for _, mode := range []string{"cancel", "close"} {
		t.Run(mode, func(t *testing.T) {
			r := actualProcessRunner(t)
			starts, check := recordCandidateLifetime(t, r)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := r.Run(ctx, candidateProcessJob(finiteBusyScript)); done <- err }()
			awaitActualStart(t, starts)
			want := error(context.Canceled)
			if mode == "cancel" {
				cancel()
			} else {
				want = ErrClosed
				if err := r.Close(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if err != want {
					t.Fatal("actual stop error", err, want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("actual stop failed to join")
			}
			check()
			r.runner.started = nil
			r.runner.reaped = nil
			if mode == "cancel" {
				assertActualCandidateHealthy(t, r)
			} else {
				assertActualCandidateHealthy(t, actualProcessRunner(t))
			}
		})
	}
}
func TestCandidateActualFourLightweightSlotsAndQueuedFifth(t *testing.T) {
	r := actualProcessRunner(t)
	starts, check := recordCandidateLifetime(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() { _, err := r.Run(ctx, candidateProcessJob(finiteBusyScript)); results <- err }()
	}
	pids := map[int]bool{}
	for i := 0; i < 4; i++ {
		pid := awaitActualStart(t, starts)
		if pids[pid] {
			t.Fatal("reused live PID")
		}
		pids[pid] = true
	}
	if len(processSlots) != 4 {
		t.Fatal("not four occupied slots", len(processSlots))
	}
	fifthCtx, cancelFifth := context.WithCancel(context.Background())
	defer cancelFifth()
	fifth := make(chan error, 1)
	entered := make(chan struct{})
	go func() {
		close(entered)
		_, err := r.Run(fifthCtx, candidateProcessJob("console.log('must never start')"))
		fifth <- err
	}()
	<-entered
	select {
	case pid := <-starts:
		t.Fatal("queued fifth started", pid)
	case <-time.After(200 * time.Millisecond):
	}
	cancelFifth()
	select {
	case err := <-fifth:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued cancel stuck")
	}
	cancel()
	for i := 0; i < 4; i++ {
		select {
		case err := <-results:
			if err != context.Canceled {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("active cancel stuck")
		}
	}
	select {
	case pid := <-starts:
		t.Fatal("fifth eventually started", pid)
	default:
	}
	check()
	r.runner.started = nil
	r.runner.reaped = nil
	assertActualCandidateHealthy(t, r)
}

func TestCandidateActualOutputEnvelopeCap(t *testing.T) {
	r := actualProcessRunner(t)
	empty := emptyOutcome()
	empty.Logs = []string{""}
	empty.Request = &Request{Method: "GET", URL: "https://synthetic.invalid", Headers: json.RawMessage(`[]`), Body: ""}
	envelope, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	for _, delta := range []int64{-1, 0, 1} {
		t.Run(fmt.Sprintf("cap_delta_%d", delta), func(t *testing.T) {
			size := OutputCap - int64(len(envelope)) + delta
			// Source log is ASCII, so exact envelope length is known without printing it.
			// Boa0.22 String.repeat charges EACH repetition to the current frame.
			// Build one64KiB chunk in its own frame, then repeat that chunk <=512 times.
			// Tail generation has a separate frame and <65536 repetitions. The exact
			// requested ASCII length and serialized envelope assertions are unchanged.
			code := fmt.Sprintf(`
function asciiChunk(){return 'x'.repeat(65536);}
function asciiTail(n){return 'x'.repeat(n);}
function finiteAscii(n){
 const chunk=asciiChunk();
 return chunk.repeat(Math.floor(n/65536))+asciiTail(n%%65536);
}
console.log(finiteAscii(%d));
`, size)
			start := time.Now()
			out, err := r.Run(context.Background(), candidateProcessJob(code))
			logBytes := 0
			for _, log := range out.Logs {
				logBytes += len(log)
			}
			t.Logf("actual-output-cap delta=%d payload_bytes=%d logs_bytes=%d elapsed_ns=%d error=%v host_error=%v", delta, size, logBytes, time.Since(start).Nanoseconds(), out.Error, err)
			if err != nil {
				t.Fatal(err)
			}
			if delta <= 0 {
				if out.Error != nil || len(out.Logs) != 1 || int64(logBytes) != size {
					t.Fatal("valid bounded outcome failed", errorTextPointer(out.Error), logBytes)
				}
			} else if out.Error == nil || !(strings.HasPrefix(*out.Error, "script outcome parse failed:") || strings.HasPrefix(*out.Error, "script runner failed (")) {
				t.Fatal("overcap must fail without successful truncation", errorTextPointer(out.Error), logBytes)
			}
		})
	}
	assertActualCandidateHealthy(t, r)
}
func errorTextPointer(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func TestCandidateActualInnerProtocolCorruption(t *testing.T) {
	r := actualProcessRunner(t)
	rows, err := loadCandidateCorpus()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, row := range rows {
		if row.ID != "request-type-corruption" && row.ID != "vars-type-corruption" {
			continue
		}
		found++
		t.Run(row.ID, func(t *testing.T) {
			out, err := r.Run(context.Background(), Job{Kind: row.Kind, Code: row.Code, Context: row.Context})
			if err != nil {
				t.Fatal(err)
			}
			want, err := DecodeOutcome(row.Expected)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(out, want) {
				t.Fatalf("frozen whole source corruption outcome mismatch: actual=%+v source=%s", out, row.Expected)
			}
		})
	}
	if found != 2 {
		t.Fatal("missing unchanged source corruption rows")
	}
	// A supplemental hostile inner serializer; outer child serializer must still
	// emit a well-formed Outcome with failure/defaults. This is not malformed
	// trusted stdin/outer framing evidence or an additional frozen-source golden.
	t.Run("inner_stringify_tamper", func(t *testing.T) {
		out, err := r.Run(context.Background(), candidateProcessJob(`JSON.stringify = () => '{"logs":42}';`))
		if err != nil || out.Error == nil || !strings.HasPrefix(*out.Error, "script outcome parse failed:") {
			t.Fatal("inner tamper became successful or invalid outer protocol", out, err)
		}
		want := failed(*out.Error)
		if !reflect.DeepEqual(out, want) {
			t.Fatal("inner parse failure leaked successful data", out)
		}
		t.Logf("supplemental-inner-serializer failure=%s", *out.Error)
	})
	assertActualCandidateHealthy(t, r)
}
