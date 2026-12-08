package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
)

func ptr(s string) *string { return &s }
func errorKind(t *testing.T, e error, want core.Kind) {
	t.Helper()
	var d core.Error
	if !errors.As(e, &d) || d.Kind != want {
		t.Fatalf("error %v want kind%d", e, want)
	}
}
func TestCLIBaseArgsClassificationRedactionAndJSON(t *testing.T) {
	c := Cluster{ContextName: "prod-eu", KubeconfigPath: ptr(" /x/kube.yaml ")}
	want := []string{"--kubeconfig", "/x/kube.yaml", "--context", "prod-eu", "--request-timeout", "20s"}
	if got := BaseArgs(c); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	k := NewKubectl("kubectl", c, nil)
	if got := k.ArgvStream("logs", "-f", "p"); !reflect.DeepEqual(got, append(want[:4:4], "logs", "-f", "p")) {
		t.Fatal(got)
	}
	c.KubeconfigPath = ptr(" ")
	if !reflect.DeepEqual(BaseArgs(c), []string{"--context", "prod-eu", "--request-timeout", "20s"}) {
		t.Fatal(BaseArgs(c))
	}
	for _, tc := range []struct {
		stderr string
		kind   core.Kind
		part   string
	}{{"Error from server (Forbidden): pods is forbidden\nmore", core.Forbidden, "cluster RBAC: Error from server (Forbidden)"}, {`Error from server (NotFound): pods "x" not found`, core.NotFound, "not found"}, {`error: the server doesn't have a resource type "rollouts"`, core.Invalid, `kubectl: error: the server doesn't have a resource type "rollouts"`}, {"", core.Invalid, "kubectl failed"}, {"error: Unauthorized token=AKIAIOSFODNN7EXAMPLE", core.Invalid, CredentialsRejectedMessage}, {"E1003 warning\nerror: You must be logged in to the server", core.Invalid, CredentialsRejectedMessage}} {
		e := ClassifyFailure("/private/kubectl", tc.stderr)
		errorKind(t, e, tc.kind)
		if !strings.Contains(e.Error(), tc.part) || strings.Contains(e.Error(), "AKIAIOSFODNN7EXAMPLE") {
			t.Fatal(e)
		}
	}
	if got := StripAWSKeys("(AKIAIOSFODNN7EXAMPLE) ASIAIOSFODNN7EXAMPLE1"); got != "([redacted]) ASIAIOSFODNN7EXAMPLE1" {
		t.Fatal(got)
	}
	if NotInstalledMessage("/data/bin/k9s") != "k9s not installed — open the Kubernetes module to install it" {
		t.Fatal("wrong installer message")
	}
	for _, raw := range []string{" \n", `{"a":1}`} {
		v, e := ParseJSON(raw)
		if e != nil || v == nil {
			t.Fatal(v, e)
		}
	}
	_, e := ParseJSON("nope")
	errorKind(t, e, core.Upstream)
	_, e = ParseJSON(`{"a":"\ud800"}`)
	errorKind(t, e, core.Upstream)
}

func TestPrivateKubectlProcess(t *testing.T) {
	if os.Getenv("OTTO_K8S_TEST_PROCESS") != "1" {
		return
	}
	index := -1
	for i, arg := range os.Args {
		if arg == "--" {
			index = i + 1
			break
		}
	}
	if index < 0 || index >= len(os.Args) {
		os.Exit(98)
	}
	switch os.Args[index] {
	case "stdin":
		b, _ := io.ReadAll(os.Stdin)
		fmt.Print(string(b))
		os.Exit(3)
	case "failure":
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(1)
	case "profile":
		fmt.Print(os.Getenv("AWS_PROFILE"))
	case "pending":
		fmt.Print("Waiting for rollout")
		os.Exit(1)
	case "unauthorized":
		fmt.Fprintln(os.Stderr, "error: You must be logged in to the server (Unauthorized)")
		os.Exit(1)
	case "endless":
		for {
			_, e := os.Stdout.Write([]byte("0123456789"))
			if e != nil {
				os.Exit(0)
			}
		}
	case "timeout":
		time.Sleep(10 * time.Second)
	case "output":
		fmt.Print("hello")
		fmt.Fprintln(os.Stderr, "oops")
		os.Exit(3)
	default:
		os.Exit(99)
	}
	os.Exit(0)
}
func processInvocation(t *testing.T, mode string) Invocation {
	t.Helper()
	program, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	return Invocation{Program: program, Args: []string{"-test.run=^TestPrivateKubectlProcess$", "--", mode}, Timeout: 3 * time.Second}
}
func privateExecutor() OSExecutor {
	return OSExecutor{Environment: []string{"OTTO_K8S_TEST_PROCESS=1", "AWS_PROFILE=daemon-default", "HOME=/private-nonexistent-otto-k8s-fixture"}}
}
func TestCLIRawStdinTimeoutMissingAndCappedProcess(t *testing.T) {
	executor := privateExecutor()
	inv := processInvocation(t, "stdin")
	inv.Stdin = []byte("hello")
	out, e := executor.Execute(context.Background(), inv)
	if e != nil || out.Status != 3 || out.Stdout != "hello" {
		t.Fatal(out, e)
	}
	inv = processInvocation(t, "profile")
	out, e = executor.Execute(context.Background(), inv)
	if e != nil || out.Stdout != "" {
		t.Fatal("inherited AWS_PROFILE survived", out, e)
	}
	inv.Env = [][2]string{{"AWS_PROFILE", "explicit"}}
	out, e = executor.Execute(context.Background(), inv)
	if e != nil || out.Stdout != "explicit" {
		t.Fatal(out, e)
	}
	inv = processInvocation(t, "timeout")
	inv.Timeout = 50 * time.Millisecond
	_, e = executor.Execute(context.Background(), inv)
	errorKind(t, e, core.Upstream)
	inv = Invocation{Program: filepath.Join(t.TempDir(), "missing-kubectl"), Timeout: time.Second}
	_, e = executor.Execute(context.Background(), inv)
	errorKind(t, e, core.Invalid)
	if !strings.Contains(e.Error(), "not installed") {
		t.Fatal(e)
	}
	cap := 100000
	inv = processInvocation(t, "endless")
	inv.StdoutCap = &cap
	start := time.Now()
	out, e = executor.Execute(context.Background(), inv)
	if e != nil || out.Status != 0 || len(out.Stdout) != cap || time.Since(start) > 2*time.Second {
		t.Fatal(out.Status, len(out.Stdout), e)
	}
	inv = processInvocation(t, "output")
	inv.StdoutCap = &cap
	out, e = executor.Execute(context.Background(), inv)
	if e != nil || out.Status != 3 || out.Stdout != "hello" || !strings.Contains(out.Stderr, "oops") {
		t.Fatal(out, e)
	}
}

type executorFunc func(context.Context, Invocation) (CLIOutput, error)

func (f executorFunc) Execute(ctx context.Context, inv Invocation) (CLIOutput, error) {
	return f(ctx, inv)
}
func TestKubectlTolerantReauthRetriesOnlyOnceAndCapPropagation(t *testing.T) {
	var calls atomic.Int32
	executor := executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls.Add(1)
		if inv.Program == "stale" {
			return CLIOutput{Status: 1, Stderr: "error: Unauthorized"}, nil
		}
		if inv.StdoutCap != nil && *inv.StdoutCap != 42 {
			t.Fatal("cap changed", inv)
		}
		return CLIOutput{Status: 1, Stdout: "Waiting for rollout"}, nil
	})
	stale := NewKubectl("stale", Cluster{ContextName: "old"}, nil)
	stale.Executor = executor
	var refreshes atomic.Int32
	stale.Reauth = func(context.Context) (*Kubectl, error) {
		refreshes.Add(1)
		fresh := NewKubectl("fresh", Cluster{ContextName: "new"}, nil)
		fresh.Executor = executor
		return fresh, nil
	}
	out, e := stale.RunTolerant(context.Background(), []string{"rollout", "status"}, time.Second)
	if e != nil || out.Status != 1 || calls.Load() != 2 || refreshes.Load() != 1 {
		t.Fatal(out, e, calls.Load(), refreshes.Load())
	}
	stale.Reauth = func(context.Context) (*Kubectl, error) { refreshes.Add(1); return stale, nil }
	calls.Store(0)
	refreshes.Store(0)
	_, e = stale.Run(context.Background(), "get", "pods")
	if !IsCredentialsRejected(e) || calls.Load() != 2 || refreshes.Load() != 1 {
		t.Fatal(e, calls.Load(), refreshes.Load())
	}
	_, e = stale.RunTimeoutCapped(context.Background(), []string{"get", "--raw", "/proxy"}, time.Second, 42)
	if !IsCredentialsRejected(e) {
		t.Fatal(e)
	}
	stale.Reauth = nil
	stale.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		return CLIOutput{Status: 1, Stderr: "Error from server (Forbidden): nope"}, nil
	})
	_, e = stale.RunTolerant(context.Background(), []string{"rollout"}, time.Second)
	errorKind(t, e, core.Forbidden)
	var raw map[string]any
	_ = json.Unmarshal([]byte(`{}`), &raw)
}
