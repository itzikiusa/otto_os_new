//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRemoteDelveKeepsDiagnosticsSeparateAndWaitsAfterStdoutCloses(t *testing.T) {
	root := t.TempDir()
	ssh := filepath.Join(root, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nIFS= read -r env\nprintf 'adapter: %s\\n' \"$env\"\nexec 1>&-\nprintf 'port on stderr\\n' >&2\nexit 9\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	input, err := os.CreateTemp(root, "preamble-")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if _, err := input.WriteString("private preamble\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := input.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	diagnostic, err := os.CreateTemp(root, "diagnostic-")
	if err != nil {
		t.Fatal(err)
	}
	defer diagnostic.Close()
	var output bytes.Buffer
	args := []string{"-T", "--", "fixture", "sh -lc stub"}
	if err := serveSSHDebugDelve(context.Background(), args, input, &output, diagnostic); err == nil || err.Error() != "exit status 9" {
		t.Fatalf("expected native SSH exit status: %v", err)
	}
	if output.String() != "1\nadapter: private preamble\n" {
		t.Fatalf("startup and stdout = %q", output.String())
	}
	text, err := os.ReadFile(diagnostic.Name())
	if err != nil || string(text) != "port on stderr\n" {
		t.Fatalf("stderr = %q, %v", text, err)
	}
}

func TestRemoteDelveCancelReapsSSH(t *testing.T) {
	root := t.TempDir()
	ssh := filepath.Join(root, "ssh")
	pidFile := filepath.Join(root, "pid")
	t.Setenv("PATH", root)
	t.Setenv("OTTO_TEST_SSH_PID", pidFile)
	script := "#!/bin/sh\nprintf '%s\\n' \"$$\" > \"$OTTO_TEST_SSH_PID\"\nprintf 'started\\n'\nexec /bin/sleep 30\n"
	if err := os.WriteFile(ssh, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- serveSSHDebugDelve(ctx, nil, input, &output, nil) }()
	deadline := time.After(3 * time.Second)
	var pid int
	for pid == 0 {
		select {
		case err := <-done:
			t.Fatalf("SSH exited before cancel: %v", err)
		case <-deadline:
			t.Fatal("SSH did not start")
		case <-time.After(5 * time.Millisecond):
			data, err := os.ReadFile(pidFile)
			if err == nil {
				pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			}
		}
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled SSH reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled SSH did not return")
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("SSH process %d was not reaped: %v", pid, err)
	}
}
