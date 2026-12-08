package scripts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Real private executable peers test process ownership, never JS semantics.
// Kernel exits avoid Go's one-second race-runtime exit delay in the synthetic
// peer. The actual supervisor runs under the parent's race detector throughout.
func TestScriptProcessPeer(t *testing.T) {

	if len(os.Args) > 1 {
		switch os.Args[len(os.Args)-1] {
		case "--scripts-peer-before-input-ok":
			fmt.Print(`{}`)
			syscall.Exit(0)
		case "--scripts-peer-before-input-fail":
			syscall.Exit(23)
		case "--scripts-peer-ignore-input":
			time.Sleep(time.Hour)
		}
	}
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "--scripts-process-peer" {
		return
	}
	raw, _ := io.ReadAll(os.Stdin)
	var job struct {
		Code string
		Ctx  struct {
			Started string `json:"started"`
		} `json:"ctx"`
	}
	if err := json.Unmarshal(raw, &job); err != nil {
		syscall.Exit(11)
	}
	if job.Ctx.Started != "" {
		if err := publishStartedMarker(job.Ctx.Started, func(writer io.Writer) error {
			_, err := io.WriteString(writer, strconv.Itoa(os.Getpid()))
			return err
		}); err != nil {
			syscall.Exit(12)
		}
	}
	switch job.Code {
	case "block":
		time.Sleep(time.Hour)
	case "cap-valid", "cap-extra", "cap-stall":
		signal.Ignore(syscall.SIGPIPE)
		_, _ = os.Stdout.Write([]byte("{}"))
		chunk := bytes.Repeat([]byte(" "), 64*1024)
		for left := OutputCap - 2; left > 0; {
			part := chunk[:min(int64(len(chunk)), left)]
			n, err := os.Stdout.Write(part)
			left -= int64(n)
			if err != nil {
				syscall.Exit(0)
			}
		}
		if job.Code == "cap-extra" {
			_, _ = os.Stdout.Write([]byte("x"))
		}
		if job.Code == "cap-stall" {
			if job.Ctx.Started != "" {
				_ = os.WriteFile(job.Ctx.Started+".cap", []byte("complete"), 0600)
			}
			time.Sleep(time.Hour)
		}
		syscall.Exit(0)
	case "exit23":
		syscall.Exit(23)
	case "oom86":
		syscall.Exit(86)
	case "signal9":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Second)
		syscall.Exit(19)
	case "malformed":
		fmt.Print("{")
		syscall.Exit(0)
	case "wrongtype":
		fmt.Print(`{"logs":42}`)
		syscall.Exit(0)
	case "echo-context":
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(raw, &fields)
		output, _ := json.Marshal(map[string]any{"logs": []string{string(fields["ctx"])}})
		_, _ = os.Stdout.Write(output)
		syscall.Exit(0)
	case "fds":
		entries, _ := os.ReadDir("/dev/fd")
		paths := []string{}
		for _, entry := range entries {
			value, err := os.Readlink("/dev/fd/" + entry.Name())
			if err == nil {
				paths = append(paths, value)
			}
		}
		raw, _ := json.Marshal(map[string]any{"logs": paths})
		_, _ = os.Stdout.Write(raw)
		syscall.Exit(0)
	case "env":
		raw, _ := json.Marshal(map[string]any{"logs": os.Environ()})
		_, _ = os.Stdout.Write(raw)
		syscall.Exit(0)
	case "default":
		fmt.Print(`{}`)
		syscall.Exit(0)
	default:
		raw, _ := json.Marshal(map[string]any{"logs": []string{strconv.Itoa(os.Getpid())}, "vars": map[string]string{"code": job.Code}})
		_, _ = os.Stdout.Write(raw)
	}
	syscall.Exit(0)
}

func processRunner(t *testing.T) *Runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runner, err := New(Options{Executable: exe, Arguments: []string{"-test.run=^TestScriptProcessPeer$", "--", "--scripts-process-peer"}, TemporaryDirectory: t.TempDir()})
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
func processJob(code, started string) Job {
	raw, _ := json.Marshal(map[string]string{"started": started})
	return Job{Kind: "pre", Code: code, Context: raw}
}

// publishStartedMarker commits readiness only after a complete write and close.
// os.WriteFile on the final name exposes an empty file between create and write.
// The same-directory rename makes waitStarted's existence check authoritative.
func publishStartedMarker(path string, write func(io.Writer) error) error {
	pending, err := os.CreateTemp(filepath.Dir(path), ".started-pending-")
	if err != nil {
		return err
	}
	defer os.Remove(pending.Name())
	defer pending.Close()
	if err = write(pending); err != nil {
		return err
	}
	if err = pending.Close(); err != nil {
		return err
	}
	return os.Rename(pending.Name(), path)
}

func waitStarted(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			pid, err := strconv.Atoi(string(raw))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatal("private child did not start", path)
		}
		time.Sleep(time.Millisecond)
	}
}
func assertReaped(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatal("owned child is still present after return", pid, err)
	}
}

func TestSupervisorFreshProcessesAndClearedEnvironment(t *testing.T) {
	t.Setenv("OTTO_SYNTHETIC_TOKEN", "must-not-inherit")
	runner := processRunner(t)
	first, err := runner.Run(context.Background(), processJob("one", ""))
	if err != nil {
		t.Fatal(err)
	}
	second, err := runner.Run(context.Background(), processJob("two", ""))
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Logs) != 1 || len(second.Logs) != 1 || first.Logs[0] == second.Logs[0] || first.Vars["code"] != "one" || second.Vars["code"] != "two" {
		t.Fatal("process or outcome state leaked", first, second)
	}
	env, err := runner.Run(context.Background(), processJob("env", ""))
	if err != nil {
		t.Fatal(err)
	}
	if len(env.Logs) != 0 {
		t.Fatal("source cleared environment was not empty", env.Logs)
	}
	for _, value := range []string{first.Logs[0], second.Logs[0]} {
		pid, _ := strconv.Atoi(value)
		assertReaped(t, pid)
	}
}

func TestSupervisorSourceCrashOOMAndOutcomeErrors(t *testing.T) {
	runner := processRunner(t)
	for _, tc := range []struct{ code, want string }{
		{"exit23", "script runner failed (exit status: 23) — the script may have exhausted memory"},
		{"oom86", "script stopped: it used more than 512 MiB of memory"},
		{"signal9", "script runner failed (signal: 9 (SIGKILL)) — the script may have exhausted memory"},
		{"malformed", "script outcome parse failed: EOF while parsing an object at line 1 column 1"},
		{"wrongtype", "script outcome parse failed: invalid type: integer `42`, expected a sequence at line 1 column 10"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			out, err := runner.Run(context.Background(), processJob(tc.code, ""))
			if err != nil || out.Error == nil || *out.Error != tc.want {
				t.Fatal("source failure changed", out, err, tc.want)
			}
			if out.Logs == nil || out.Tests == nil || out.Vars == nil || out.Request != nil {
				t.Fatal("source failure defaults changed", out)
			}
		})
	}
	out, err := runner.Run(context.Background(), processJob("default", ""))
	if err != nil || out.Error != nil || out.Logs == nil || out.Tests == nil || out.Vars == nil {
		t.Fatal("source defaulted outcome rejected", out, err)
	}
}

func TestSupervisorTimeoutKillsAndReapsBeforeReturning(t *testing.T) {
	runner := processRunner(t)
	runner.timeout = 150 * time.Millisecond
	started := filepath.Join(t.TempDir(), "started")
	began := time.Now()
	out, err := runner.Run(context.Background(), processJob("block", started))
	if err != nil || out.Error == nil || *out.Error != "script timed out after 0 s and was stopped" || time.Since(began) > 3*time.Second {
		t.Fatal("source timeout changed", out, err, time.Since(began))
	}
	assertReaped(t, waitStarted(t, started))
}

func TestSupervisorCallerCancellationAndCloseJoinChildren(t *testing.T) {
	for _, closeRunner := range []bool{false, true} {
		t.Run(fmt.Sprint(closeRunner), func(t *testing.T) {
			runner := processRunner(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := filepath.Join(t.TempDir(), "started")
			done := make(chan error, 1)
			go func() { _, err := runner.Run(ctx, processJob("block", started)); done <- err }()
			pid := waitStarted(t, started)
			if closeRunner {
				if err := runner.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			err := <-done
			if closeRunner && err != ErrClosed {
				t.Fatal("closed runner did not stop active job", err)
			}
			if !closeRunner && err != context.Canceled {
				t.Fatal("caller cancellation became script success/failure", err)
			}
			assertReaped(t, pid)
			if closeRunner {
				if _, err := runner.Run(context.Background(), processJob("default", "")); err != ErrClosed {
					t.Fatal("closed runner accepted another job", err)
				}
			}
		})
	}
}

func TestSupervisorFourDaemonWideSlotsAndCanceledQueue(t *testing.T) {
	first, second := processRunner(t), processRunner(t)
	var wg sync.WaitGroup
	var pids []int
	for i := 0; i < 4; i++ {
		runner := first
		if i%2 != 0 {
			runner = second
		}
		path := filepath.Join(t.TempDir(), "started")
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = runner.Run(context.Background(), processJob("block", path)) }()
		pids = append(pids, waitStarted(t, path))
	}
	queuedPath := filepath.Join(t.TempDir(), "queued")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := first.Run(ctx, processJob("default", queuedPath)); done <- err }()
	time.Sleep(40 * time.Millisecond)
	if _, err := os.Stat(queuedPath); !os.IsNotExist(err) {
		t.Fatal("fifth child bypassed daemon-wide admission", err)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatal("queued cancellation changed", err)
	}
	if _, err := os.Stat(queuedPath); !os.IsNotExist(err) {
		t.Fatal("canceled queued child spawned", err)
	}
	_ = first.Close()
	_ = second.Close()
	wg.Wait()
	for _, pid := range pids {
		assertReaped(t, pid)
	}
}

func TestSupervisorOwnedAbsoluteExecutableAndClosedAdmission(t *testing.T) {
	if _, err := New(Options{Executable: "from-PATH"}); err == nil {
		t.Fatal("relative runtime lookup accepted")
	}
	runner := processRunner(t)
	if err := runner.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := runner.Run(context.Background(), processJob("default", ""))
	if err != ErrClosed || out.Error != nil {
		t.Fatal("closed supervisor reported synthetic script outcome", out, err)
	}
}

func TestDecodeOutcomePreservesSourceSerdeDefaultsAndTypes(t *testing.T) {
	for _, raw := range []string{`{}`, `[]`, `{"unknown":true}`} {
		out, err := DecodeOutcome([]byte(raw))
		if err != nil || out.Logs == nil || out.Tests == nil || out.Vars == nil {
			t.Fatal(raw, out, err)
		}
	}
	for _, raw := range []string{`null`, `{"logs":null}`, `{"logs":[1]}`, `{"vars":{"x":null}}`, `{"tests":[{"name":"x"}]}`, `{"error":2}`, `{"logs":[],"logs":[]}`} {
		if _, err := DecodeOutcome([]byte(raw)); err == nil {
			t.Fatal("source malformed/wrong-type outcome accepted", raw)
		}
	}
	out, err := DecodeOutcome([]byte(`{"logs":["one"],"vars":{"x":"1","x":"2"},"tests":[{"name":"ok","passed":true}],"request":{"method":"GET","url":"synthetic","headers":[{"z":1,"a":2}],"body":""}}`))
	if err != nil || out.Vars["x"] != "2" || out.Tests[0].Error != nil || !strings.Contains(string(out.Request.Headers), `"z":1,"a":2`) {
		t.Fatal("source map/default/header order changed", out, err)
	}
}

func TestSupervisorOutputCapUsesSourceCappedDecode(t *testing.T) {
	for _, code := range []string{"cap-valid", "cap-extra"} {
		t.Run(code, func(t *testing.T) {
			runner := processRunner(t)
			out, err := runner.Run(context.Background(), processJob(code, ""))
			if err != nil || out.Error != nil || out.Logs == nil || out.Vars == nil {
				t.Fatal("source capped valid JSON plus whitespace was rejected", out, err)
			}
		})
	}
}

func TestSupervisorCappedProducerStillHasDeadlineAndIsReaped(t *testing.T) {
	runner := processRunner(t)
	runner.timeout = 3 * time.Second
	path := filepath.Join(t.TempDir(), "started")
	done := make(chan Outcome, 1)
	go func() {
		out, err := runner.Run(context.Background(), processJob("cap-stall", path))
		if err != nil {
			t.Error(err)
		}
		done <- out
	}()
	pid := waitStarted(t, path)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(path + ".cap"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("producer never reached actual output cap")
		}
		time.Sleep(time.Millisecond)
	}
	out := <-done
	if out.Error == nil || *out.Error != "script timed out after 3 s and was stopped" {
		t.Fatal("capped producer escaped deadline", out)
	}
	assertReaped(t, pid)
}

func TestSupervisorMissingExecutableKeepsSourceErrorText(t *testing.T) {
	runner, err := New(Options{Executable: filepath.Join(t.TempDir(), "not-present"), TemporaryDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	out, err := runner.Run(context.Background(), processJob("default", ""))
	if err != nil || out.Error == nil || *out.Error != "script runner failed to start: No such file or directory (os error 2)" {
		t.Fatal("source OS error text changed", out, err)
	}
}

func TestSupervisorEarlyStdinCloseUsesExitStatusAndCanCancelBlockedInput(t *testing.T) {
	for _, mode := range []string{"--scripts-peer-before-input-ok", "--scripts-peer-before-input-fail", "--scripts-peer-ignore-input"} {
		t.Run(mode, func(t *testing.T) {
			runner := processRunner(t)
			runner.arguments[len(runner.arguments)-1] = mode
			if mode == "--scripts-peer-ignore-input" {
				runner.timeout = 150 * time.Millisecond
			}
			out, err := runner.Run(context.Background(), processJob(strings.Repeat("x", 1024*1024), ""))
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "--scripts-peer-before-input-ok":
				if out.Error != nil {
					t.Fatal("ignored early stdin error replaced successful child", out)
				}
			case "--scripts-peer-before-input-fail":
				if out.Error == nil || !strings.Contains(*out.Error, "exit status: 23") {
					t.Fatal("early child exit status was lost", out)
				}
			case "--scripts-peer-ignore-input":
				if out.Error == nil || !strings.Contains(*out.Error, "timed out") {
					t.Fatal("blocked input escaped deadline", out)
				}
			}
		})
	}
}

func TestSupervisorChildDoesNotInheritPrivateParentFile(t *testing.T) {
	parentPath := filepath.Join(t.TempDir(), "synthetic-parent-state")
	if err := os.WriteFile(parentPath, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.Open(parentPath)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	runner := processRunner(t)
	out, err := runner.Run(context.Background(), processJob("fds", ""))
	if err != nil || out.Error != nil {
		t.Fatal(out, err)
	}
	for _, path := range out.Logs {
		if path == parentPath {
			t.Fatal("parent state descriptor reached child")
		}
	}
}

func TestSourceEmptyScriptsBypassChildAndCloneSnapshots(t *testing.T) {
	runner, err := New(Options{Executable: filepath.Join(t.TempDir(), "must-not-start")})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	request := Request{Method: "GET", URL: "synthetic", Headers: json.RawMessage(`[{"key":"X","value":"v"}]`), Body: "body"}
	vars := map[string]string{"z": "2", "a": "1"}
	before, err := runner.RunPre(context.Background(), " \t\n", request, vars)
	if err != nil || before.Error != nil || before.Request == nil {
		t.Fatal("empty pre script spawned or failed", before, err)
	}
	before.Vars["a"] = "changed"
	before.Request.Headers[0] = ' '
	if vars["a"] != "1" || request.Headers[0] != '[' {
		t.Fatal("empty source snapshots shared mutable ownership")
	}
	after, err := runner.RunPost(context.Background(), " ", Response{}, vars)
	if err != nil || after.Error != nil || after.Request != nil || after.Vars["a"] != "1" {
		t.Fatal("empty post snapshot changed", after, err)
	}
}

func TestSourceContextOrderAndHeaderMemberOrder(t *testing.T) {
	runner := processRunner(t)
	vars := map[string]string{"z": "2", "a": "1"}
	request := Request{Method: "GET", URL: "synthetic", Headers: json.RawMessage(`[{"z":1,"a":2}]`), Body: ""}
	pre, err := runner.RunPre(context.Background(), "echo-context", request, vars)
	want := `{"vars":{"a":"1","z":"2"},"req":{"method":"GET","url":"synthetic","headers":[{"z":1,"a":2}],"body":""}}`
	if err != nil || pre.Error != nil || len(pre.Logs) != 1 || pre.Logs[0] != want {
		t.Fatal("source pre context/stringify order changed", pre, err, want)
	}
	post, err := runner.RunPost(context.Background(), "echo-context", Response{Code: 201, Status: "Created", ResponseTime: 7, Headers: map[string]string{"z": "2", "a": "1"}, BodyText: "text"}, vars)
	want = `{"vars":{"a":"1","z":"2"},"resp":{"code":201,"status":"Created","response_time":7,"headers":{"a":"1","z":"2"},"body_text":"text"}}`
	if err != nil || post.Error != nil || len(post.Logs) != 1 || post.Logs[0] != want {
		t.Fatal("source post context/stringify order changed", post, err, want)
	}
}
