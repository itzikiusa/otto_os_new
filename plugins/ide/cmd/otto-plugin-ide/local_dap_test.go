//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

type dapMessage struct {
	Type       string         `json:"type"`
	RequestSeq int            `json:"request_seq"`
	Success    bool           `json:"success"`
	Message    string         `json:"message"`
	Event      string         `json:"event"`
	Body       map[string]any `json:"body"`
}

type dapFixture struct {
	t       *testing.T
	next    int
	reader  *bufio.Reader
	writer  io.Writer
	pending []dapMessage
}

func (f *dapFixture) send(command string, args any) int {
	f.t.Helper()
	f.next++
	body, err := json.Marshal(map[string]any{"type": "request", "seq": f.next, "command": command, "arguments": args})
	if err != nil {
		f.t.Fatal(err)
	}
	if err := locallsp.WriteMessage(f.writer, body); err != nil {
		f.t.Fatalf("send %s: %v", command, err)
	}
	return f.next
}

func (f *dapFixture) take(match func(dapMessage) bool, waitingFor string) dapMessage {
	f.t.Helper()
	for i, msg := range f.pending {
		if match(msg) {
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			return msg
		}
	}
	for {
		raw, err := locallsp.ReadMessage(f.reader)
		if err != nil {
			f.t.Fatalf("waiting for %s: %v", waitingFor, err)
		}
		var msg dapMessage
		if err = json.Unmarshal(raw, &msg); err != nil {
			f.t.Fatal(err)
		}
		if match(msg) {
			return msg
		}
		f.pending = append(f.pending, msg)
	}
}

func (f *dapFixture) response(id int, command string) map[string]any {
	f.t.Helper()
	msg := f.take(func(msg dapMessage) bool { return msg.Type == "response" && msg.RequestSeq == id }, command)
	if !msg.Success {
		f.t.Fatalf("%s: %s", command, msg.Message)
	}
	return msg.Body
}

func (f *dapFixture) call(command string, args any) map[string]any {
	f.t.Helper()
	return f.response(f.send(command, args), command)
}

func (f *dapFixture) event(event string) map[string]any {
	f.t.Helper()
	return f.take(func(msg dapMessage) bool { return msg.Type == "event" && msg.Event == event }, event).Body
}

func buildDAPWorker(t *testing.T, ctx context.Context) string {
	t.Helper()
	worker := filepath.Join(t.TempDir(), "otto-plugin-ide")
	cmd := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-p", "2", "-o", worker, ".")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build IDE worker: %v\n%s", err, output)
	}
	return worker
}

func TestLocalDAPCancelBeforePortReapsChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	worker := buildDAPWorker(t, ctx)
	root := t.TempDir()
	adapter := filepath.Join(root, "dlv")
	pidFile := filepath.Join(root, "adapter.pid")
	if err := os.WriteFile(adapter, []byte(`#!/bin/sh
printf '%s\n' "$$" > adapter.pid
printf 'fixture startup diagnostic\n' >&2
exec /bin/sleep 60
`), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, worker, "--local-debug-dap", "dlv", adapter)
	cmd.Dir = root
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}()
	var pid int
	for pid == 0 {
		if raw, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
		if ctx.Err() != nil {
			t.Fatal("fixture adapter never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() {
		// The PID came from the isolated adapter we started and is used only
		// as a cleanup backstop for a failing test.
		if group, err := syscall.Getpgid(pid); err == nil && group == cmd.Process.Pid {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	status, err := io.ReadAll(stderr)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("canceled startup unexpectedly succeeded")
	}
	var reply struct {
		Ready bool   `json:"ready"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(status, &reply); err != nil || reply.Ready ||
		!strings.Contains(reply.Error, "failed to report listening port") {
		t.Fatalf("missing bounded startup failure: %q, %v", status, err)
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("canceled startup left adapter PID %d alive: %v", pid, err)
	}
}

func TestLocalDAPRealAdapterParity(t *testing.T) {
	if os.Getenv("OTTO_IDE_TEST_DLV") == "" && os.Getenv("OTTO_IDE_TEST_LLDB_DAP") == "" {
		t.Skip("set OTTO_IDE_TEST_DLV or OTTO_IDE_TEST_LLDB_DAP for the real local fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	worker := buildDAPWorker(t, ctx)
	for _, tc := range []struct{ profile, env, file, source string }{
		{"dlv", "OTTO_IDE_TEST_DLV", "main.go", "package main\nfunc main() {\n value := 40\n value += 2\n println(value)\n}\n"},
		{"lldb-dap", "OTTO_IDE_TEST_LLDB_DAP", "main.cpp", "int main() {\n volatile int value = 40;\n value += 2;\n return value == 42 ? 0 : 1;\n}\n"},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			executable := os.Getenv(tc.env)
			if executable == "" {
				t.Skipf("set %s", tc.env)
			}
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			source, target := filepath.Join(root, tc.file), filepath.Join(root, "fixture")
			if err := os.WriteFile(source, []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			line := 3
			var build *exec.Cmd
			if tc.profile == "dlv" {
				line = 4
				build = exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-gcflags=-N -l", "-o", target, source)
				build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOWORK=off")
			} else {
				build = exec.CommandContext(ctx, "clang++", "-g", "-O0", "-o", target, source)
			}
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("compile isolated debuggee: %v\n%s", err, out)
			}
			native := exerciseDAP(t, ctx, tc.profile, executable, "", root, target, source, line)
			candidate := exerciseDAP(t, ctx, tc.profile, executable, worker, root, target, source, line)
			if !reflect.DeepEqual(native, candidate) {
				t.Fatalf("native stops %v differ from Go-backed stops %v", native, candidate)
			}
		})
	}
}

func exerciseDAP(t *testing.T, ctx context.Context, profile, adapter, worker, root, program, source string, line int) []int {
	t.Helper()
	var cmd *exec.Cmd
	switch {
	case worker != "":
		cmd = exec.CommandContext(ctx, worker, "--local-debug-dap", profile, adapter)
	case profile == "dlv":
		cmd = exec.CommandContext(ctx, adapter, "dap", "--listen=127.0.0.1:0")
	default:
		cmd = exec.CommandContext(ctx, adapter)
	}
	cmd.Dir = root
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	diagnostics, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if cmd.ProcessState == nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}()
	reader, diagnosticReader := bufio.NewReader(out), bufio.NewReader(diagnostics)
	wire := &dapFixture{t: t, reader: reader, writer: in}
	if profile == "dlv" {
		if worker != "" {
			line, err := diagnosticReader.ReadString('\n')
			if err != nil || !strings.Contains(line, `"ready":true`) {
				t.Fatalf("Go Delve startup %q: %v", line, err)
			}
		} else {
			line, err := reader.ReadString('\n')
			address, found := strings.CutPrefix(strings.TrimSpace(line), "DAP server listening at: ")
			if err != nil || !found || !strings.HasPrefix(address, "127.0.0.1:") {
				t.Fatalf("native Delve startup %q: %v", line, err)
			}
			dial := net.Dialer{}
			conn, err := dial.DialContext(ctx, "tcp4", address)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if deadline, ok := ctx.Deadline(); ok {
				_ = conn.SetDeadline(deadline)
			}
			wire.reader, wire.writer = bufio.NewReader(conn), conn
			go io.Copy(io.Discard, reader)
		}
	}
	go io.Copy(io.Discard, diagnosticReader)
	wire.call("initialize", map[string]any{"adapterID": profile, "linesStartAt1": true, "columnsStartAt1": true, "pathFormat": "path"})
	launchArgs := map[string]any{"mode": "exec", "program": program, "cwd": root, "stopOnEntry": false}
	launch := wire.send("launch", launchArgs)
	wire.event("initialized")
	wire.call("setBreakpoints", map[string]any{"source": map[string]any{"path": source}, "breakpoints": []map[string]int{{"line": line}}})
	wire.call("configurationDone", map[string]any{})
	wire.response(launch, "launch")
	var stops []int
	for _, expected := range []int{line, line + 1} {
		paused := wire.event("stopped")
		thread := paused["threadId"]
		stack := wire.call("stackTrace", map[string]any{"threadId": thread})
		frames := stack["stackFrames"].([]any)
		first := frames[0].(map[string]any)
		got := int(first["line"].(float64))
		if got != expected {
			t.Fatalf("%s paused at %d, want %d", profile, got, expected)
		}
		stops = append(stops, got)
		scopes := wire.call("scopes", map[string]any{"frameId": first["id"]})
		if len(scopes["scopes"].([]any)) == 0 {
			t.Fatalf("missing scopes at %s line %d", profile, got)
		}
		if expected == line {
			wire.call("next", map[string]any{"threadId": thread})
		} else {
			wire.call("continue", map[string]any{"threadId": thread})
		}
	}
	wire.event("terminated")
	wire.call("disconnect", map[string]any{"terminateDebuggee": true})
	_ = in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("adapter did not exit cleanly: %v", err)
	}
	return stops
}
