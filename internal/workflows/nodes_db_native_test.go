//go:build (darwin || linux) && cgo

package workflows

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
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Root-only: an explicit real Redis binary owns a disposable, non-persistent
// loopback database. No installed/user server or inherited Redis config is used.
func TestWorkflowDatabaseActualPrivateRedisReadAndWriteGuard(t *testing.T) {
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
	s, store, _, _ := workflowService(t)
	actualWorkflowDatabase(t, s, store)
	if _, e := store.db.Writer.Exec(`UPDATE users SET is_root=1 WHERE id='u'`); e != nil {
		t.Fatal(e)
	}
	params, _ := json.Marshal(map[string]any{"host": "127.0.0.1", "port": port, "database": 0})
	connection, e := connectionsrepo.New(store.db).Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: ptrString("w"), Name: "private Redis", Kind: connectionsrepo.Redis, Params: params, ReadOnly: true, CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	run := func(statement string) WorkflowRun {
		t.Helper()
		p, _ := json.Marshal(map[string]any{"connection_id": connection.ID, "statement": statement, "confirm_write": true})
		wf, e := store.Create(context.Background(), "w", "Private Redis", "", "", Graph{Nodes: []Node{{ID: "db", Kind: "db_query", Params: p}}}, "u")
		if e != nil {
			t.Fatal(e)
		}
		admitted, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: ptrString("u"), Input: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		return awaitWorkflow(t, store, admitted.ID)
	}
	read := run("GET fixture")
	if read.Status != RunSuccess || !strings.Contains(string(read.Nodes[0].Output), "answer") || !strings.Contains(string(read.Nodes[0].Output), `"rows_returned":1`) {
		t.Fatal(read)
	}
	write := run("DEL fixture")
	if write.Status != RunError || write.Nodes[0].Error == nil || !strings.Contains(*write.Nodes[0].Error, "db_query:") || !strings.Contains(*write.Nodes[0].Error, "read-only") {
		t.Fatal(write)
	}
	unchanged := run("GET fixture")
	if unchanged.Status != RunSuccess || !strings.Contains(string(unchanged.Nodes[0].Output), "answer") {
		t.Fatal("workflow confirm_write bypassed actual readonly guard", unchanged)
	}
}
