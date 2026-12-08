//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

func TestSSHLanguageServerWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	worker := filepath.Join(root, "otto-plugin-ide")
	if output, err := exec.CommandContext(ctx, "go", "build", "-p", "2", "-o", worker, ".").CombinedOutput(); err != nil {
		t.Fatalf("build worker: %v\n%s", err, output)
	}
	if out, err := exec.CommandContext(ctx, worker, "--ssh-editor-lsp-protocol").Output(); err != nil || string(out) != "1\n" {
		t.Fatalf("SSH LSP capability = %q, %v", out, err)
	}
	ssh := `#!/bin/sh
[ -z "${OTTO_IDE_SSH_LSP_ARGS+x}" ] && [ "$1" = "-T" ] && [ "$2" = "--" ] && [ "$3" = "fixture@localhost" ] && [ "$4" = "sh -c 'echo resolved argv'" ] || exit 17
echo "$$" > "$FIXTURE_PID"
if [ "${FIXTURE_STALL:-0}" = "1" ]; then
    exec /bin/sleep 60
fi
exec /bin/cat
`
	if err := os.WriteFile(filepath.Join(root, "ssh"), []byte(ssh), 0700); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal([]string{"-T", "--", "fixture@localhost", "sh -c 'echo resolved argv'"})
	pidFile := filepath.Join(root, "ssh.pid")
	cmd := exec.CommandContext(ctx, worker, "--ssh-editor-lsp")
	cmd.Env = []string{"PATH=" + root + ":/usr/bin:/bin", "FIXTURE_PID=" + pidFile, "OTTO_IDE_SSH_LSP_ARGS=" + string(args)}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	initial := `{"jsonrpc":"2.0","id":"initialize-α","method":"initialize"}`
	if _, err := stdin.Write([]byte("\r\nContent-Type: application/vscode-jsonrpc\r\n Content-Length: " + strconv.Itoa(len(initial)) + "\r\n\r\n" + initial)); err != nil {
		t.Fatal(err)
	}
	if body, err := locallsp.ReadMessage(bufio.NewReader(stdout)); err != nil || string(body) != initial {
		t.Fatalf("framed SSH exchange = %q, %v", body, err)
	}
	child, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(child)))
	if err != nil {
		t.Fatal(err)
	}
	if pid == cmd.Process.Pid {
		t.Fatal("the Go worker was replaced by the SSH child")
	}
	if err = stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatalf("worker EOF: %v", err)
	}
	if err = syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("SSH child %d still alive after EOF: %v", pid, err)
	}
	t.Run("stdin EOF reaps an unresponsive SSH child", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "ssh.pid")
		cmd := exec.CommandContext(ctx, worker, "--ssh-editor-lsp")
		cmd.Env = []string{"PATH=" + root + ":/usr/bin:/bin", "FIXTURE_PID=" + pidFile,
			"FIXTURE_STALL=1", "OTTO_IDE_SSH_LSP_ARGS=" + string(args)}
		pipe, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}()
		var child []byte
		deadline := time.Now().Add(2 * time.Second)
		for len(child) == 0 && time.Now().Before(deadline) {
			child, _ = os.ReadFile(pidFile)
			if len(child) == 0 {
				time.Sleep(5 * time.Millisecond)
			}
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(child)))
		if err != nil {
			t.Fatalf("unresponsive fixture child did not start: %v", err)
		}
		if err := pipe.Close(); err != nil {
			t.Fatal(err)
		}
		reap := make(chan error, 1)
		go func() { reap <- cmd.Wait() }()
		select {
		case err := <-reap:
			if err == nil {
				t.Fatal("expected timeout to terminate the unresponsive process")
			}
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-reap
			t.Fatal("worker did not exit within its EOF deadline")
		}
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("SSH child %d still alive after timeout: %v", pid, err)
		}
	})

}
