//go:build (darwin || linux) && cgo

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"otto/internal/connectionsrepo"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Root-only mounted application, real private Redis process and actual DB service.
func TestWorkflowDatabaseMountedHTTPActualPrivateRedis(t *testing.T) {
	executable := os.Getenv("OTTO_WORKFLOW_REDIS_SERVER")
	if executable == "" {
		t.Skip("root-only explicit private Redis executable")
	}
	if !filepath.IsAbs(executable) {
		t.Fatal("private Redis executable must be absolute")
	}
	reservation, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := reservation.Addr().(*net.TCPAddr).Port
	reservation.Close()
	dir := t.TempDir()
	command := exec.Command(executable, "--bind", "127.0.0.1", "--port", strconv.Itoa(port), "--save", "", "--appendonly", "no", "--dir", dir, "--daemonize", "no", "--protected-mode", "yes")
	command.Dir = dir
	command.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "TMPDIR=" + dir}
	var log bytes.Buffer
	command.Stdout = &log
	command.Stderr = &log
	if e := command.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	t.Cleanup(func() {
		_ = command.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = command.Process.Kill()
			<-done
		}
	})
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, e := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("private Redis startup failed", e)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Seed actual state using Redis' real RESP socket; success below is produced
	// by the actual database Service/Redis driver, never a response stub.
	c, e := net.DialTimeout("tcp", address, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	_ = c.SetDeadline(time.Now().Add(time.Second))
	if _, e := fmt.Fprint(c, "*3\r\n$3\r\nSET\r\n$7\r\nfixture\r\n$6\r\nanswer\r\n"); e != nil {
		t.Fatal(e)
	}
	seeded, e := bufio.NewReader(c).ReadString('\n')
	c.Close()
	if e != nil || seeded != "+OK\r\n" {
		t.Fatal(seeded, e)
	}

	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "mounted-workflow-database", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Mounted Database", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	params, _ := json.Marshal(map[string]any{"host": "127.0.0.1", "port": port, "database": 0})
	connection, e := connectionsrepo.New(f.store).Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: &ws.ID, Name: "mounted private Redis", Kind: connectionsrepo.Redis, Params: params, ReadOnly: true, CreatedBy: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	run := func(statement string) workflows.WorkflowRun {
		t.Helper()
		p, _ := json.Marshal(map[string]any{"connection_id": connection.ID, "statement": statement, "confirm_write": true})
		graph := workflows.Graph{Nodes: []workflows.Node{{ID: "db", Kind: "db_query", Params: p}}}
		body, _ := json.Marshal(map[string]any{"name": "Mounted Database", "graph": graph})
		wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", string(body), token, nil))
		admitted := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{}`, token, nil))
		end := time.Now().Add(10 * time.Second)
		for {
			got := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "GET", "/api/v1/workflow-runs/"+admitted.ID, "", token, nil))
			if got.Status == workflows.RunSuccess || got.Status == workflows.RunError {
				return got
			}
			if time.Now().After(end) {
				t.Fatal("mounted database driver failed to settle", got)
			}
			time.Sleep(time.Millisecond)
		}
	}
	read := run("GET fixture")
	if read.Status != workflows.RunSuccess || len(read.Nodes) != 1 || !strings.Contains(string(read.Nodes[0].Output), "answer") || !strings.Contains(string(read.Nodes[0].Output), `"rows_returned":1`) {
		t.Fatal("actual database pointer not mounted", read)
	}
	write := run("DEL fixture")
	if write.Status != workflows.RunError || write.Nodes[0].Error == nil || !strings.Contains(*write.Nodes[0].Error, "db_query:") || !strings.Contains(*write.Nodes[0].Error, "read-only") {
		t.Fatal(write)
	}
	unchanged := run("GET fixture")
	if unchanged.Status != workflows.RunSuccess || !strings.Contains(string(unchanged.Nodes[0].Output), "answer") {
		t.Fatal("mounted workflow overrode source confirm_write=false", unchanged)
	}
	// This HTTP request reaches the same actual app DB runtime as the workflow;
	// a separate workflow-only registry or executor cannot satisfy this assertion.
	direct := call(t, f.app.handler, "POST", "/api/v1/connections/"+connection.ID+"/db/query", `{"statement":"GET fixture"}`, token, nil)
	status(t, direct, 200)
	if !strings.Contains(direct.Body.String(), "answer") {
		t.Fatal(direct.Body.String())
	}
}
