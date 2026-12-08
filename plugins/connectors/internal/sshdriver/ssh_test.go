package sshdriver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPlanUsesPTYCompatibleArgsAndExplicitSingleJumpKey(t *testing.T) {
	profile := Profile{
		Host: "target.test", User: "dev", Port: json.RawMessage(`"+2207"`),
		Jump: "bastion@[2001:db8::10]:2222", IdentityFile: "/keys/fi'xture%p",
		HasAliveInterval: true,
	}
	result, err := Plan(profile)
	if err != nil {
		t.Fatal(err)
	}
	if result.Program != "ssh" {
		t.Fatalf("unexpected command: %#v", result)
	}
	want := []string{
		"-o", "StrictHostKeyChecking=accept-new", "-o", "ServerAliveCountMax=2",
		"-i", "/keys/fi'xture%p", "-o", "IdentitiesOnly=yes", "-p", "2207", "-o",
		"ProxyCommand=ssh -i '/keys/fi'\\''xture%%p' -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 -o GSSAPIAuthentication=no -o ControlMaster=no -o ControlPath=none -p 2222 -W %h:%p -- 'bastion@2001:db8::10'",
		"--", "dev@target.test",
	}
	if !reflect.DeepEqual(result.Args, want) {
		t.Fatalf("argv %+q, want %+q", result.Args, want)
	}
	profile.Jump = "dev@first.test,second.test"
	result, err = Plan(profile)
	if err != nil || !reflect.DeepEqual(result.Args[len(result.Args)-4:], []string{"-J", profile.Jump, "--", "dev@target.test"}) {
		t.Fatalf("multi-hop OpenSSH selection changed: %#v, %v", result, err)
	}
}

func TestPlanPreservesLoginShellAndRefusesInvalidArgs(t *testing.T) {
	shell, err := Plan(Profile{Shell: "/bin/zsh"})
	if err != nil || shell.Program != "/bin/zsh" || !reflect.DeepEqual(shell.Args, []string{"-l"}) {
		t.Fatalf("login shell: %#v, %v", shell, err)
	}
	for _, profile := range []Profile{
		{Host: "-o"}, {Host: "fixture", User: "a b"}, {Host: "fixture", Jump: "-o"},
		{Host: "fixture", Port: json.RawMessage(`"65536"`)},
	} {
		if _, err := Plan(profile); err == nil {
			t.Errorf("accepted invalid SSH profile %#v", profile)
		}
	}
}

func TestOpenSSHPlanParsesWithoutConnecting(t *testing.T) {
	executable, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("OpenSSH is not installed")
	}
	result, err := Plan(Profile{
		Host: "target.test", User: "dev", Port: json.RawMessage(`2222`),
		Jump: "bastion.test", IdentityFile: filepath.Join(t.TempDir(), "fixture-key"),
	})
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-G", "-F", os.DevNull}, result.Args...)
	output, err := exec.Command(executable, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("OpenSSH rejected generated argv: %s: %v", output, err)
	}
	for _, value := range []string{"user dev", "hostname target.test", "port 2222", "proxycommand ssh -i "} {
		if !strings.Contains(string(output), "\n"+value) && !strings.HasPrefix(string(output), value) {
			t.Fatalf("OpenSSH configuration missing %q: %s", value, output)
		}
	}
}

func TestProbeUsesOwnedHeadlessSSHChildAndCapturesFailure(t *testing.T) {
	fixture := fixtureSSH(t, "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$OTTO_SSH_TEST_ARGS\"\nprintf 'fixture denial\\n' >&2\nexit 23\n")
	logPath := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("OTTO_SSH_TEST_ARGS", logPath)
	result, err := probe(context.Background(), fixture, Profile{Host: "fixture.test", User: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Kind != "exit" || result.ExitStatus != "exit status: 23" || result.Stderr != "fixture denial\n" {
		t.Fatalf("unmatched probe response: %#v", result)
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "BatchMode=yes\n") ||
		!strings.Contains(string(log), "StrictHostKeyChecking=accept-new\n") ||
		!strings.HasSuffix(string(log), "--\ndev@fixture.test\nexit\n") {
		t.Fatalf("headless argv: %q", log)
	}
}

func TestCancelledProbeReapsOwnedProcess(t *testing.T) {
	fixture := fixtureSSH(t, "#!/bin/sh\nexec /bin/sleep 30\n")
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := probe(ctx, fixture, Profile{Host: "fixture.test"}); err != context.DeadlineExceeded {
		t.Fatalf("cancel error: %v", err)
	}
	if time.Since(start) >= time.Second {
		t.Fatal("cancel left fixture child running")
	}
}

func fixtureSSH(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
