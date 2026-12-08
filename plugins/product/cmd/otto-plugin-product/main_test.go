package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestVersionOneSearchReturnsZeroAndRemainsAvailableAfterInvalidInput(t *testing.T) {
	frames := strings.NewReader(strings.Join([]string{
		`{"version":1,"input":{"text":"first transcript","needle":"absent","budget":10}}`,
		`{"version":1,"input":{"text":"fixture-only text","needle":"","budget":10}}`,
		`{"version":1,"input":{"text":"ος οσ","needle":"ος","folded":true,"budget":10}}`,
	}, "\n"))
	var output bytes.Buffer
	if err := serve(frames, &output); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "fixture-only") {
		t.Fatal("worker reply captured submitted text")
	}
	replies := json.NewDecoder(&output)
	var got [3]struct {
		Version int    `json:"version"`
		Output  *int   `json:"output"`
		Error   string `json:"error"`
	}
	for i := range got {
		if err := replies.Decode(&got[i]); err != nil {
			t.Fatal(err)
		}
		if got[i].Version != protocolVersion {
			t.Fatalf("reply version %d", got[i].Version)
		}
	}
	if got[0].Output == nil || *got[0].Output != 0 || got[0].Error != "" {
		t.Fatalf("miss %+v", got[0])
	}
	if got[1].Output != nil || got[1].Error == "" {
		t.Fatalf("invalid %+v", got[1])
	}
	if got[2].Output == nil || *got[2].Output != 1 || got[2].Error != "" {
		t.Fatalf("valid after invalid %+v", got[2])
	}
}
