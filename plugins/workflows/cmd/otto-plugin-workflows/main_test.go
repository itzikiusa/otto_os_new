package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-workflows/internal/workflows"
)

func TestWorkerOrdersFrozenWorkflowGraphs(t *testing.T) {
	fixture, err := os.ReadFile("../../internal/workflows/testdata/scheduler-goldens.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Replays []struct {
			Name     string
			Graph    workflows.Graph
			Numbered map[string]uint32
		}
	}
	if err := json.Unmarshal(fixture, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, replay := range corpus.Replays {
		t.Run(replay.Name, func(t *testing.T) {
			positions := make(map[string]int, len(replay.Graph.Nodes))
			for index, node := range replay.Graph.Nodes {
				positions[node.ID] = index
			}
			var edges [][2]int
			for _, edge := range replay.Graph.Edges {
				edges = append(edges, [2]int{positions[edge.Source], positions[edge.Target]})
			}
			wire, err := json.Marshal(edges)
			if err != nil {
				t.Fatal(err)
			}
			request := fmt.Sprintf(`{"version":1,"input":{"node_count":%d,"edges":%s}}`, len(positions), wire)
			var transcript bytes.Buffer
			if err := serve(strings.NewReader(request), &transcript); err != nil {
				t.Fatal(err)
			}
			var reply struct {
				Version int   `json:"version"`
				Output  []int `json:"output"`
			}
			if err := json.Unmarshal(transcript.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if reply.Version != 1 || len(reply.Output) != len(replay.Graph.Nodes) {
				t.Fatalf("invalid reply: %s", transcript.Bytes())
			}
			numbered := make(map[string]uint32, len(replay.Numbered))
			var step uint32
			for _, index := range reply.Output {
				node := replay.Graph.Nodes[index]
				if _, ran := replay.Numbered[node.ID]; ran {
					step++
					numbered[node.ID] = step
				}
			}
			for id, number := range replay.Numbered {
				if numbered[id] != number {
					t.Fatalf("%s received step %d, want %d", id, numbered[id], number)
				}
			}
		})
	}
}

func TestWorkerGraphOrderUsesNodeAndEdgeOrderAndRejectsMalformedGraphs(t *testing.T) {
	input := strings.NewReader(strings.Join([]string{
		`{"version":1,"input":{"node_count":5,"edges":[[0,2],[0,1],[1,3],[2,4]]}}`,
		`{"version":1,"input":{"node_count":2,"edges":[[0,1],[1,0]]}}`,
		`{"version":1,"input":{"node_count":1,"edges":[[0,1]]}}`,
		`{"version":1,"input":{"node_count":1,"edges":[[0,0,1]]}}`,
		`{"version":1,"input":{"node_count":1,"edges":[[null,0]]}}`,
		`{"version":1,"input":{"node_count":0,"edges":[]}}`,
	}, "\n"))
	var output bytes.Buffer
	if err := serve(input, &output); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		`{"version":1,"output":[0,2,1,4,3]}`,
		`{"version":1,"error":"workflow graph has a cycle"}`,
		`{"version":1,"error":"invalid workflow graph edge"}`,
		`{"version":1,"error":"invalid workflow graph edge"}`,
		`{"version":1,"error":"invalid workflow graph edge"}`,
		`{"version":1,"output":[]}`,
	}, "\n") + "\n"
	if output.String() != want {
		t.Fatalf("want %s, got %s", want, output.String())
	}
}

func TestWorkerPlansSavedRetriesWithoutBranchOrStatusText(t *testing.T) {
	input := strings.NewReader(strings.Join([]string{
		`{"version":1,"input":{"node_count":6,"edges":[[0,2],[2,3],[0,1],[1,3],[4,5]],"retry":{"start":0,"include_downstream":false,"blocked":[3,5]}}}`,
		`{"version":1,"input":{"node_count":6,"edges":[[0,2],[2,3],[0,1],[1,3],[4,5]],"retry":{"start":0,"include_downstream":false,"blocked":[0,5]}}}`,
		`{"version":1,"input":{"node_count":6,"edges":[[0,2],[2,3],[0,1],[1,3],[4,5]],"retry":{"start":0,"include_downstream":true,"blocked":[3,5]}}}`,
		`{"version":1,"input":{"node_count":1,"edges":[],"retry":{"start":1,"include_downstream":true}}}`,
		`{"version":1,"input":{"node_count":1,"edges":[],"retry":{"start":0,"include_downstream":false,"blocked":[null]}}}`,
	}, "\n"))
	var output bytes.Buffer
	if err := serve(input, &output); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		`{"version":1,"output":{"decision":"blocked","reachable_edges":[0,2,1]}}`,
		`{"version":1,"output":{"decision":"retry_one","reachable_edges":[0,2,1]}}`,
		`{"version":1,"output":{"decision":"retry_downstream","reachable_edges":[0,2,1]}}`,
		`{"version":1,"error":"invalid workflow retry plan"}`,
		`{"version":1,"error":"invalid workflow retry plan"}`,
	}, "\n") + "\n"
	if output.String() != want {
		t.Fatalf("want %s, got %s", want, output.String())
	}
}
