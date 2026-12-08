package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/skillstatic"
)

const fixtureMaxFrame = 16 * 1024 * 1024

func TestWorkerStdio(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "otto-plugin-skills-lab")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-p", "2", "-o", bin, "./cmd/otto-plugin-skills-lab")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build worker: %v\n%s", err, out)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: example\n---\n# Example skill\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "symlink")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	pathFrame := func(path string) []byte {
		field, err := json.Marshal(path)
		if err != nil {
			t.Fatal(err)
		}
		return []byte(fmt.Sprintf("{\"version\":1,\"input\":{\"path\":%s}}\n", field))
	}
	validFrame := pathFrame(dir)
	wantReport, err := json.Marshal(skillstatic.Review(dir))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("invalid frames leave worker ready for next review", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin)
		cmd.Stdin = bytes.NewReader(bytes.Join([][]byte{
			[]byte("{\n{\"version\":2,\"input\":{}}\n{\"version\":1,\"input\":null}\n"),
			pathFrame("relative"), pathFrame(link), validFrame, validFrame,
		}, nil))
		raw, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasSuffix(raw, []byte("\n")) {
			t.Fatal("worker must terminate each reply with a newline")
		}
		replies := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
		if len(replies) != 7 {
			t.Fatalf("received %d replies for 7 frames", len(replies))
		}
		for idx, rawReply := range replies {
			var reply struct {
				Version int             `json:"version"`
				Output  json.RawMessage `json:"output"`
				Error   string          `json:"error"`
			}
			if err := json.Unmarshal(rawReply, &reply); err != nil || reply.Version != 1 {
				t.Fatalf("reply %d is not a versioned response: %s", idx, rawReply)
			}
			if idx < 5 && (reply.Error == "" || reply.Output != nil) {
				t.Fatalf("invalid request %d received %s", idx, rawReply)
			}
			if idx >= 5 && (reply.Error != "" || !bytes.Equal(reply.Output, wantReport)) {
				t.Fatalf("valid request %d received %s, want report %s", idx, rawReply, wantReport)
			}
		}
	})

	t.Run("sampled telemetry contains only a duration and classified outcome", func(t *testing.T) {
		const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
		frame := func(path, telemetry string) []byte {
			out := bytes.TrimSuffix(pathFrame(path), []byte("}\n"))
			return append(out, []byte(`,"telemetry":`+telemetry+"}\n")...)
		}
		sampled := `{"traceparent":"` + traceparent + `"}`
		cmd := exec.CommandContext(ctx, bin)
		cmd.Stdin = bytes.NewReader(bytes.Join([][]byte{
			validFrame,
			frame(dir, sampled),
			frame("private-relative-path", sampled),
			frame(dir, `{"traceparent":42,"private":"omit-me"}`),
		}, nil))
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		replies := bytes.Split(bytes.TrimSuffix(out, []byte("\n")), []byte("\n"))
		if len(replies) != 4 {
			t.Fatalf("received %d replies for 4 frames", len(replies))
		}
		for index, want := range []string{"", "ok", "error", ""} {
			var response struct {
				Error     string          `json:"error"`
				Output    json.RawMessage `json:"output"`
				Telemetry json.RawMessage `json:"telemetry"`
			}
			if err := json.Unmarshal(replies[index], &response); err != nil {
				t.Fatal(err)
			}
			if index == 2 && response.Error == "" || index != 2 && !bytes.Equal(response.Output, wantReport) {
				t.Fatalf("telemetry changed request outcome: %s", replies[index])
			}
			if want == "" {
				if response.Telemetry != nil {
					t.Fatalf("unexpected telemetry in %s", replies[index])
				}
				continue
			}
			var measurement map[string]json.RawMessage
			if err := json.Unmarshal(response.Telemetry, &measurement); err != nil {
				t.Fatal(err)
			}
			var duration uint64
			if len(measurement) != 2 || string(measurement["outcome"]) != fmt.Sprintf("%q", want) || json.Unmarshal(measurement["duration_ns"], &duration) != nil {
				t.Fatalf("unexpected telemetry in %s", replies[index])
			}
		}
	})

	t.Run("inventory capability and ordered file rows", func(t *testing.T) {
		if output, err := exec.CommandContext(ctx, bin, "--file-inventory-protocol").Output(); err != nil || string(output) != "1\n" {
			t.Fatalf("inventory capability probe = %q, %v", output, err)
		}
		payload, err := json.Marshal(map[string]any{"version": 1, "input": map[string]string{
			"path": dir, "operation": "file_inventory",
		}})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, bin)
		cmd.Stdin = bytes.NewReader(append(payload, '\n'))
		output, err := cmd.Output()
		info, statErr := os.Stat(filepath.Join(dir, "SKILL.md"))
		if err != nil || statErr != nil || string(output) != fmt.Sprintf("{\"version\":1,\"output\":[{\"path\":\"SKILL.md\",\"size\":%d,\"binary\":false}]}\n", info.Size()) {
			t.Fatalf("inventory output = %s, worker error = %v, stat error = %v", output, err, statErr)
		}
	})

	t.Run("file-open preview preserves the original path and sends literal source text", func(t *testing.T) {
		if output, err := exec.CommandContext(ctx, bin, "--file-read-protocol").Output(); err != nil || string(output) != "1\n" {
			t.Fatalf("file-read capability = %q, %v", output, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "source.md"), []byte("<tag> & value\n"), 0600); err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(map[string]any{"version": 1, "input": map[string]string{
			"path": dir, "operation": "file_read", "relative_path": "source.md", "requested_path": "alias.md",
		}})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, bin)
		cmd.Stdin = bytes.NewReader(append(payload, '\n'))
		output, err := cmd.Output()
		if err != nil || !bytes.Contains(output, []byte(`"path":"alias.md","content":"<tag> & value\n","binary":false`)) {
			t.Fatalf("file-open worker response = %s, %v", output, err)
		}
	})

	t.Run("matrix snapshot projects cells and a terminal result", func(t *testing.T) {
		if output, err := exec.CommandContext(ctx, bin, "--matrix-protocol").Output(); err != nil || string(output) != "1\n" {
			t.Fatalf("matrix capability = %q, %v", output, err)
		}
		cmd := exec.CommandContext(ctx, bin)
		cmd.Stdin = bytes.NewBufferString(`{"version":1,"input":{"operation":"matrix_project","matrix":{"expected_cells":1,"matrix_status":"running","runs":[{"eval_id":"fixture","provider":"test","skill":null,"prompt":"small","status":"done","composite_score":89.5,"best_iteration":2,"proofs":[{"iteration":2,"status":"passed"}]}]}}}` + "\n")
		output, err := cmd.Output()
		const want = `{"version":1,"output":{"cells":[{"eval_id":"fixture","provider":"test","skill":"","prompt":"small","status":"done","composite_score":89.5,"proof_status":"passed","best_iteration":2}],"terminal_status":"done"}}` + "\n"
		if err != nil || string(output) != want {
			t.Fatalf("matrix response = %s, %v", output, err)
		}
	})

	t.Run("multiplex mode preserves real operation outputs and IDs", func(t *testing.T) {
		if output, err := exec.CommandContext(ctx, bin, "--skills-lab-driver-protocol").Output(); err != nil || string(output) != "1\n" {
			t.Fatalf("shared-worker capability = %q, %v", output, err)
		}
		var frames bytes.Buffer
		encode := json.NewEncoder(&frames)
		for id, op := range []string{"file_inventory", "static_review"} {
			if err := encode.Encode(map[string]any{"version": 1, "id": id + 1, "operation": op, "path": dir}); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(ctx, bin, "--skills-lab-driver")
		cmd.Stdin = &frames
		output, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		decoded := json.NewDecoder(bytes.NewReader(output))
		replies := make(map[uint64]json.RawMessage, 2)
		for decoded.More() {
			var frame struct {
				Version int             `json:"version"`
				ID      uint64          `json:"id"`
				Output  json.RawMessage `json:"output"`
				Error   *driverError    `json:"error"`
			}
			if err := decoded.Decode(&frame); err != nil || frame.Version != 1 || frame.Error != nil {
				t.Fatalf("invalid shared-worker response: %#v, %v", frame, err)
			}
			replies[frame.ID] = frame.Output
		}
		if len(replies) != 2 || !bytes.Equal(replies[2], wantReport) || !bytes.Contains(replies[1], []byte(`"path":"SKILL.md"`)) {
			t.Fatalf("shared-worker replies differ: %s", output)
		}
	})

	t.Run("oversized input exits and emits no partial response", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin)
		cmd.Stdin = bytes.NewReader(append(bytes.Repeat([]byte(" "), fixtureMaxFrame), '\n'))
		out, err := cmd.Output()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(out) != 0 {
			t.Fatalf("oversized frame produced %d bytes, error %v", len(out), err)
		}
	})
}
