package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkerReportsOnlySampledDiagnostics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "otto-plugin-git")
	build := exec.CommandContext(ctx, "go", "build", "-p", "2", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build worker: %v\n%s", err, out)
	}
	dir := t.TempDir()
	isolated := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	init := exec.CommandContext(ctx, "git", "-C", dir, "init", "--quiet", "--initial-branch=fixture", "--template=")
	init.Env = append(init.Environ(), isolated...)
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("init Git fixture: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("isolated fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	good := map[string]any{"path": dir, "suppress_untracked": false}
	bad := map[string]any{"path": filepath.Join(dir, "missing-private-path")}
	const sampled = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	const unsampled = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00"
	var frames bytes.Buffer
	encoder := json.NewEncoder(&frames)
	for _, req := range []struct {
		input map[string]any
		trace string
	}{
		{input: good},
		{input: good, trace: sampled},
		{input: bad, trace: sampled},
		{input: good, trace: unsampled},
	} {
		frame := map[string]any{"version": 1, "input": req.input}
		if req.trace != "" {
			frame["telemetry"] = map[string]string{"traceparent": req.trace}
		}
		if err := encoder.Encode(frame); err != nil {
			t.Fatal(err)
		}
	}
	worker := exec.CommandContext(ctx, binary)
	worker.Env = append(worker.Environ(), isolated...)
	worker.Stdin = &frames
	raw, err := worker.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		t.Fatal("the worker must terminate each reply with a newline")
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(lines) != 4 {
		t.Fatalf("received %d replies for 4 frames", len(lines))
	}

	var original json.RawMessage
	for index, wantOutcome := range []string{"", "ok", "error", ""} {
		var reply struct {
			Version   int             `json:"version"`
			Output    json.RawMessage `json:"output"`
			Error     string          `json:"error"`
			Telemetry json.RawMessage `json:"telemetry"`
		}
		if err := json.Unmarshal(lines[index], &reply); err != nil || reply.Version != 1 {
			t.Fatalf("reply %d: %s, error %v", index, lines[index], err)
		}
		if wantOutcome == "error" {
			if reply.Error == "" || reply.Output != nil {
				t.Fatalf("expected a worker error, got %s", lines[index])
			}
		} else if index == 0 {
			var status struct {
				Branch  string `json:"branch"`
				Changes []struct {
					Path string `json:"path"`
				} `json:"changes"`
			}
			if err := json.Unmarshal(reply.Output, &status); err != nil || reply.Error != "" ||
				status.Branch != "fixture" || len(status.Changes) != 1 || status.Changes[0].Path != "readme.txt" {
				t.Fatalf("unexpected Git status: %s", lines[index])
			}
			original = reply.Output
		} else if reply.Error != "" || !bytes.Equal(original, reply.Output) {
			t.Fatalf("telemetry changed worker output: %s", lines[index])
		}
		if wantOutcome == "" {
			if reply.Telemetry != nil {
				t.Fatalf("unexpected measurements in reply %d", index)
			}
			continue
		}
		var measurement map[string]json.RawMessage
		var duration uint64
		if json.Unmarshal(reply.Telemetry, &measurement) != nil || len(measurement) != 2 ||
			string(measurement["outcome"]) != `"`+wantOutcome+`"` ||
			json.Unmarshal(measurement["duration_ns"], &duration) != nil || duration == 0 {
			t.Fatalf("invalid sampled measurement in reply %d: %s", index, reply.Telemetry)
		}
	}
}
