//go:build unix

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

const notebookFixture = `
import os, sys
print('{"ready":true}', flush=True)
for line in sys.stdin:
    sys.stdout.write(line)
    sys.stdout.flush()
`

func TestLocalNotebookPreservesPythonOutputAndReapsOnControlEOF(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("local Python 3 interpreter is unavailable")
	}
	input, control := io.Pipe()
	packets, output := io.Pipe()
	defer control.Close()
	defer packets.Close()

	completed := make(chan error, 1)
	go func() {
		completed <- runLocalNotebook([]string{python, notebookFixture,
			`{"traceparent":"00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"}`}, input, output)
		output.Close()
	}()

	lines := bufio.NewReader(packets)
	banner, err := lines.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var ready notebookStartup
	if err := json.Unmarshal(banner, &ready); err != nil || ready.Status != "ready" || ready.PID <= 1 {
		t.Fatalf("expected worker startup envelope and Python PID, got %s (%v)", banner, err)
	}
	if ready.Telemetry == nil || ready.Telemetry.Outcome != "ok" || ready.Telemetry.DurationNS == 0 {
		t.Fatalf("missing bounded startup measurement: %s", banner)
	}
	if line, err := lines.ReadString('\n'); err != nil || line != "{\"ready\":true}\n" {
		t.Fatalf("expected original Python banner, got %q (%v)", line, err)
	}
	for _, frame := range []string{"{\"count\":1,\"unicode\":\"λ\"}\n", "{\"count\":2}\n"} {
		if _, err := fmt.Fprint(control, frame); err != nil {
			t.Fatal(err)
		}
		if actual, err := lines.ReadString('\n'); err != nil || actual != frame {
			t.Fatalf("Python bytes changed: got %q, expected %q (%v)", actual, frame, err)
		}
	}
	control.Close()
	select {
	case err := <-completed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker survived parent control EOF")
	}
	if err := syscall.Kill(ready.PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("owned Python process remained alive: %v", err)
	}
}
