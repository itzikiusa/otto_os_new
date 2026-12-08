package browser

import (
	"context"
	"fmt"
	"github.com/gorilla/websocket"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Test-only process peer. The production executable never contains this init.
// Root explicitly opts in to launching this existing Go test executable; fixed
// serve argv/isolated environment ensure no installed Lightpanda is consulted.
func init() {
	if os.Getenv("OTTO_BROWSER_CHILD_FIXTURE") != "1" || len(os.Args) < 2 || os.Args[1] != "serve" {
		return
	}
	port := ""
	for i := 2; i+1 < len(os.Args); i++ {
		if os.Args[i] == "--port" {
			port = os.Args[i+1]
		}
	}
	if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
		os.Exit(91)
	}
	fmt.Println("private Lightpanda process peer started")
	server := http.Server{Addr: "127.0.0.1:" + port, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer c.Close()
		for {
			if _, _, e = c.ReadMessage(); e != nil {
				return
			}
		}
	})}
	if server.ListenAndServe() != nil {
		os.Exit(92)
	}
	os.Exit(0)
}
func TestRootOnlyPrivateLightpandaProcessRestartClose(t *testing.T) {
	if os.Getenv("OTTO_BROWSER_TEST_CHILD_PROCESS") != "1" {
		t.Skip("root-owned explicit private child-process execution")
	}
	binary, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "lightpanda.log")
	if e = os.WriteFile(log, []byte("prior crash preserved\n"), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	process, e := StartLightpanda(ctx, binary, dir, []string{"OTTO_BROWSER_CHILD_FIXTURE=1", "PATH=/usr/bin:/bin"})
	if e != nil {
		t.Fatal(e)
	}
	defer process.Close()
	process.mu.Lock()
	first := process.child
	pid := first.cmd.Process.Pid
	process.mu.Unlock()
	if e = first.cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(4 * time.Second)
	restarted := false
	for time.Now().Before(deadline) {
		process.mu.Lock()
		child := process.child
		different := child != nil && child.cmd.Process.Pid != pid
		process.mu.Unlock()
		if different && waitLightpandaReady(ctx, process.port, time.Second) {
			restarted = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !restarted {
		t.Fatal("supervisor did not restart private child")
	}
	if e = process.Close(); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(log)
	if !strings.HasPrefix(string(raw), "prior crash preserved\n") || strings.Count(string(raw), "private Lightpanda process peer started") < 2 {
		t.Fatal(string(raw))
	}
	process.mu.Lock()
	child := process.child
	process.mu.Unlock()
	if child != nil {
		t.Fatal("Close retained process ownership")
	}
}
