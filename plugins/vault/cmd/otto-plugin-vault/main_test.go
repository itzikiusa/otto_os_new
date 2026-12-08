package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-vault/internal/graph"
)

func TestWorkerHandlesRequestsAndRejectsMalformedFrames(t *testing.T) {
	input := strings.NewReader(strings.Join([]string{
		`{"version":0,"input":{}}`,
		`{"version":1,"input":null}`,
		`{"version":1,"input":{"options":{"mode":"local"}}}`,
		`{"version":1,"input":{"notes":[{"path":"a.md","title":"A"}]}}`,
		"",
	}, "\n"))
	var output bytes.Buffer
	if err := serve(input, &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected four response frames, got %d", len(lines))
	}
	for _, line := range lines[:3] {
		var reply struct {
			Version int    `json:"version"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &reply); err != nil || reply.Version != 1 || reply.Error == "" {
			t.Fatalf("expected a versioned worker error, got %s (%v)", line, err)
		}
	}
	var ok struct {
		Version int `json:"version"`
		Output  struct {
			Paths []string `json:"paths"`
			Flags []uint16 `json:"flags"`
		} `json:"output"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &ok); err != nil || ok.Version != 1 ||
		len(ok.Output.Paths) != 1 || ok.Output.Paths[0] != "a.md" || len(ok.Output.Flags) != 1 || ok.Output.Flags[0] != 0 {
		t.Fatalf("expected a default-scope graph with a numeric flags array, got %s (%v)", lines[3], err)
	}
}

func TestWorkerProjectsCompactHostSnapshot(t *testing.T) {
	frame := []byte(`{"version":1,"input":{"columns":{
		"paths":["svc/a.md","b.md"],"titles":["A","B"],"types":["Flow","flow"],"reserved":[false,false],
		"link_sources":["svc/a.md"],"link_targets":["b.md"],
		"tag_paths":["svc/a.md"],"tag_values":["ops"],
		"ghost_sources":["b.md"],"ghost_targets":["Missing"]
	},"options":{"ghosts":true}},"telemetry":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}}`)
	result := new(worker).process(frame)
	projection, ok := result.Output.(*graph.Payload)
	if result.Error != "" || !ok {
		t.Fatalf("compact host request failed: %+v", result)
	}
	if len(projection.Paths) != 3 || projection.Paths[2] != "ghost:Missing" ||
		len(projection.Edges) != 4 || projection.TagOffsets[1] != 1 {
		t.Fatalf("compact host snapshot was not projected: %+v", result.Output)
	}
	if !strings.Contains(string(mustJSON(t, result)), `"outcome":"ok"`) {
		t.Fatalf("sampled request did not carry a successful measurement: %+v", result)
	}
}

func TestSwitcherSnapshotChangesAndProcessReset(t *testing.T) {
	input := strings.NewReader(strings.Join([]string{
		`{"version":1,"input":{"switcher":{"snapshot":5,"query":"a"}}}`,
		`{"version":1,"input":{"switcher":{"snapshot":5,"query":"a","candidates":[{"path":"a.md","title":"A","search":["a.md","a"]}]}}}`,
		`{"version":1,"input":{"switcher":{"snapshot":5,"query":"a"}}}`,
		`{"version":1,"input":{"switcher":{"snapshot":6,"query":"a"}}}`,
		`{"version":1,"input":{"switcher":{"snapshot":6,"query":"a","candidates":[]}}}`,
		`{"version":1,"input":{"switcher":{"snapshot":5,"query":"a"}}}`,
		"",
	}, "\n"))
	var output bytes.Buffer
	if err := serve(input, &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("expected six replies, got %d", len(lines))
	}
	for i, line := range lines {
		var reply struct {
			Output struct {
				Found bool `json:"found"`
				Hits  []struct {
					Path string `json:"path"`
				} `json:"hits"`
			} `json:"output"`
		}
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("invalid reply %d: %v", i, err)
		}
		if wantFound := i == 1 || i == 2 || i == 4; reply.Output.Found != wantFound {
			t.Fatalf("reply %d found %v, want %v: %s", i, reply.Output.Found, wantFound, line)
		}
		if i == 1 || i == 2 {
			if len(reply.Output.Hits) != 1 || reply.Output.Hits[0].Path != "a.md" {
				t.Fatalf("reply %d did not project the current snapshot: %s", i, line)
			}
		}
		if i == 4 && len(reply.Output.Hits) != 0 {
			t.Fatalf("empty snapshot reused stale results: %s", line)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
