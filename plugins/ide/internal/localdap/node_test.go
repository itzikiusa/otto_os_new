package localdap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeInspectorLaunchAndControlPipeCleanup(t *testing.T) {
	node := os.Getenv("OTTO_IDE_TEST_NODE")
	if node == "" {
		var err error
		node, err = exec.LookPath("node")
		if err != nil {
			t.Skip("Node is unavailable")
		}
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "fixture.js")
	if err := os.WriteFile(program, []byte("console.log('ran after debugger continued');\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	control, stop := io.Pipe()
	defer stop.Close()
	logStream, emit := io.Pipe()
	defer logStream.Close()
	result := make(chan error, 1)
	go func() {
		defer emit.Close()
		result <- RunNodeInspector(ctx, node, []string{"--enable-source-maps", program}, control, emit)
	}()
	reader := bufio.NewReader(logStream)
	readyLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var ready inspectorStartup
	if err := json.Unmarshal([]byte(readyLine), &ready); err != nil || !ready.Ready || ready.PID == 0 || ready.Port == 0 {
		t.Fatalf("unexpected inspector readiness: %q (%v)", readyLine, err)
	}
	go func() { _, _ = io.Copy(io.Discard, reader) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/list", ready.Port), nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Contains(body, []byte(program)) || !bytes.Contains(body, []byte(ready.Path)) {
		t.Fatalf("wrong inspector target: %s (%v)", body, err)
	}

	if err := stop.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-result:
	case <-ctx.Done():
		t.Fatal("closing the host control pipe did not stop the worker")
	}
	if out, err := exec.Command("ps", "-p", fmt.Sprint(ready.PID), "-o", "pid=").Output(); err == nil {
		t.Fatalf("inspected child was not reaped: %s", out)
	}
}

func TestNodeInspectorReportsFailureBeforeReady(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	control, stop := io.Pipe()
	defer stop.Close()
	var logs bytes.Buffer
	err = RunNodeInspector(ctx, node, []string{"--otto-fixture-invalid-switch", "/unused.js"}, control, &logs)
	if err == nil {
		t.Fatal("Node launch failure returned success")
	}
	var status inspectorStartup
	if jsonErr := json.Unmarshal(logs.Bytes(), &status); jsonErr != nil || status.Ready ||
		!strings.Contains(status.Error, "bad option") {
		t.Fatalf("wrong startup failure: %q (%v)", logs.String(), jsonErr)
	}
}

func TestNodeInspectorAnnouncementsStayOnTheLoopback(t *testing.T) {
	port, path := inspectorEndpoint("Debugger listening on ws://127.0.0.1:32117/abc-123")
	if port != 32117 || path != "/abc-123" {
		t.Fatalf("wrong endpoint %d %q", port, path)
	}
	for _, line := range []string{
		"debug text here ws://127.0.0.1:32117/x",
		"Debugger listening on ws://192.0.2.1:32117/x",
		"Debugger listening on ws://127.0.0.1:0/x",
		"Debugger listening on ws://user@127.0.0.1:32117/x",
		"Debugger listening on ws://127.0.0.1:32117/x#fragment",
		"Debugger listening on ws://127.0.0.1:32117/x path",
	} {
		if candidate, _ := inspectorEndpoint(line); candidate != 0 {
			t.Errorf("unexpected parsed endpoint: %q", line)
		}
	}
}
