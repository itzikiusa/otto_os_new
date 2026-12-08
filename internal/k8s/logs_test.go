package k8s

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"otto/internal/core"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLogArgumentsTargetsValidationAndTail(t *testing.T) {
	q := LogsQuery{Container: ptr(" web "), Tail: int64ptr(100), Since: ptr(" 10m "), Previous: boolptr(true), Follow: boolptr(true), Timestamps: boolptr(true)}
	want := []string{"logs", "--namespace=shop", "--container=web", "--tail=100", "--since=10m", "--previous", "--timestamps", "-f", "--", "web-1"}
	if got := LogsArgs("shop", "web-1", q); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	want = []string{"logs", "--selector=app=web,tier=fe", "--prefix", "--max-log-requests=100", "--all-containers", "--namespace=shop", "--tail=200", "-f"}
	if got := LogTargetArgs("shop", SelectorLogTarget("app=web,tier=fe"), LogsQuery{Tail: int64ptr(200), Follow: boolptr(true)}); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if got := LogsArgs("shop", "p", LogsQuery{Since: ptr("2026-09-01T10:00:00Z"), Tail: int64ptr(-1)}); strings.Join(got, " ") != "logs --namespace=shop --since-time=2026-09-01T10:00:00Z --limit-bytes=5242880 -- p" {
		t.Fatal(got)
	}
	if got := LogsArgs("shop", "p", LogsQuery{Tail: int64ptr(1 << 62)}); !strings.Contains(strings.Join(got, " "), "--tail=100000") {
		t.Fatal(got)
	}
	for _, bad := range []string{"--context=x", "-A", "a b", ""} {
		if ValidateLogTarget("shop", PodLogTarget(bad), LogsQuery{}) == nil || ValidateLogTarget(bad, PodLogTarget("p"), LogsQuery{}) == nil {
			t.Fatal(bad)
		}
		if bad != "" && ValidateLogTarget("shop", PodLogTarget("p"), LogsQuery{Container: &bad}) == nil {
			t.Fatal(bad)
		}
	}
	if ValidateLogTarget("shop", SelectorLogTarget(" "), LogsQuery{}) == nil || ValidateLogTarget("shop", SelectorLogTarget("--context=x"), LogsQuery{}) != nil {
		t.Fatal("selector fence mismatch")
	}
	got := LogTargetArgs("shop", SelectorLogTarget("x=y"), LogsQuery{Container: ptr("nginx")})
	if strings.Contains(strings.Join(got, " "), "--all-containers") || !strings.Contains(strings.Join(got, " "), "--container=nginx") {
		t.Fatal(got)
	}
	var b strings.Builder
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	capped := CapLogTail(b.String(), 100)
	if !strings.HasPrefix(capped, "[otto: output truncated to the last 100 bytes]\n") || !strings.HasSuffix(capped, "line 999\n") || len(capped) >= 200 || CapLogTail("short", 100) != "short" {
		t.Fatal(capped)
	}
	if got := CapLogTail("aaaééé\nend", 8); !strings.HasSuffix(got, "end") || strings.Contains(got, "�") {
		t.Fatal(got)
	}
}
func int64ptr(v int64) *int64 { return &v }
func boolptr(v bool) *bool    { return &v }

func TestPrivateLogProcess(t *testing.T) {
	if os.Getenv("OTTO_K8S_LOG_TEST_PROCESS") != "1" {
		return
	}
	mode := ""
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	switch mode {
	case "tail":
		for i := 0; i < 20000; i++ {
			fmt.Printf("line %d\n", i)
		}
		fmt.Fprintln(os.Stderr, "bad")
	case "heavy":
		for i := 0; i < 4000; i++ {
			fmt.Fprintln(os.Stderr, "warning: some noisy kubectl message here")
		}
		fmt.Print("done\n")
	case "stream":
		fmt.Print("a\nb\n")
		fmt.Fprintln(os.Stderr, "oops token=AKIAIOSFODNN7EXAMPLE")
	case "idle":
		fmt.Print("start\n")
		time.Sleep(30 * time.Second)
	case "inherited-pipe":
		child := exec.Command(os.Args[0], "-test.run=^TestPrivateLogProcess$", "--", "idle")
		child.Stdout, child.Stderr, child.Env = os.Stdout, os.Stderr, os.Environ()
		if e := child.Start(); e != nil {
			os.Exit(97)
		}
		if e := os.WriteFile(os.Getenv("OTTO_PRIVATE_LOG_PID"), []byte(strconv.Itoa(child.Process.Pid)), 0600); e != nil {
			os.Exit(96)
		}
		fmt.Print("parent\n")
		time.Sleep(30 * time.Second)
	case "forbidden":
		fmt.Fprintln(os.Stderr, "Error from server (Forbidden): no pods")
		os.Exit(1)
	default:
		os.Exit(99)
	}
	os.Exit(0)
}
func logInvocation(t *testing.T, mode string) Invocation {
	t.Helper()
	p, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	return Invocation{Program: p, Args: []string{"-test.run=^TestPrivateLogProcess$", "--", mode}}
}
func privateLogs() LogRunner {
	return LogRunner{Environment: []string{"OTTO_K8S_LOG_TEST_PROCESS=1", "HOME=/private-nonexistent-otto-k8s-log-fixture"}}
}
func TestLogsTailRingDeadlineAndFollowLifecycle(t *testing.T) {
	runner := privateLogs()
	status, text, stderr, e := runner.readCapped(context.Background(), logInvocation(t, "tail"), 1000, 3*time.Second)
	if e != nil || status != 0 || !strings.HasPrefix(text, "[otto: output truncated to the last 1000 bytes]\n") || !strings.HasSuffix(text, "line 19999\n") || len(text) >= 1100 || !strings.Contains(stderr, "bad") {
		t.Fatal(status, text, stderr, e)
	}
	_, _, _, e = runner.readCapped(context.Background(), logInvocation(t, "idle"), 1000, 50*time.Millisecond)
	errorKind(t, e, core.Upstream)
	for _, mode := range []string{"stream", "heavy"} {
		stream, e := runner.follow(context.Background(), logInvocation(t, mode))
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(stream)
		stream.Close()
		if e != nil {
			t.Fatal(e)
		}
		if mode == "stream" && (!strings.HasPrefix(string(b), "a\nb\n") || !strings.Contains(string(b), "[kubectl] oops") || strings.Contains(string(b), "AKIAIOSFODNN7EXAMPLE")) {
			t.Fatal(string(b))
		}
		if mode == "heavy" && (!strings.HasPrefix(string(b), "done\n") || len(b) > StderrRing+100) {
			t.Fatal(len(b), string(b))
		}
	}
	stream, e := runner.follow(context.Background(), logInvocation(t, "idle"))
	if e != nil {
		t.Fatal(e)
	}
	first := make([]byte, 6)
	if _, e = io.ReadFull(stream, first); e != nil || string(first) != "start\n" {
		t.Fatal(string(first), e)
	}
	done := make(chan struct{})
	go func() { stream.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("follow close did not kill/reap child")
	}
}

func TestLogsPublicValidationAndFailure(t *testing.T) {
	k := NewKubectl("/no-such-private-kubectl", Cluster{}, nil)
	r := privateLogs()
	_, e := r.Fetch(context.Background(), k, "shop", PodLogTarget("--context=x"), LogsQuery{})
	errorKind(t, e, core.Invalid)
	_, e = r.Follow(context.Background(), k, "shop", PodLogTarget("p"), LogsQuery{})
	errorKind(t, e, core.Invalid)
	inv := logInvocation(t, "forbidden")
	k.Program = inv.Program
	k.Base = inv.Args
	_, e = r.Fetch(context.Background(), k, "shop", PodLogTarget("p"), LogsQuery{Follow: boolptr(true)})
	errorKind(t, e, core.Forbidden)
}

func TestLogCancellationRetiresReadEvenWhenDescendantHoldsPipe(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "pid")
	runner := privateLogs()
	runner.Environment = append(runner.Environment, "OTTO_PRIVATE_LOG_PID="+pidPath)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, e := runner.follow(ctx, logInvocation(t, "inherited-pipe"))
	if e != nil {
		t.Fatal(e)
	}
	defer stream.Close()
	// Only this private self-reexec descendant is retired; no user process lookup.
	defer func() {
		if raw, e := os.ReadFile(pidPath); e == nil {
			pid, _ := strconv.Atoi(string(raw))
			if pid > 0 {
				if p, e := os.FindProcess(pid); e == nil {
					_ = p.Kill()
				}
			}
		}
	}()
	first := make([]byte, 7)
	if _, e = io.ReadFull(stream, first); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := io.Copy(io.Discard, stream); done <- e }()
	cancel()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation left the log reader blocked on inherited stdout")
	}
}
