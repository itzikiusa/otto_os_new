package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkerAcceptsMultipleAccountingRequests(t *testing.T) {
	const frames = `{"version":1,"input":{"operation":"estimate","model":"claude-opus-5-5","cache_write_tokens":1000000,"cache_write_1h_tokens":400000}}
{"version":1,"input":{"operation":"compare","ours":[{"day":"2026-10-02","provider":"codex","model":"codex","input_tokens":7,"total_tokens":7}],"theirs":[]}}
{"version":2,"input":{"operation":"estimate"}}
{"version":1,"input":{"operation":"unknown"}}
`
	var output bytes.Buffer
	if err := serve(strings.NewReader(frames), &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	read := func(target any) {
		t.Helper()
		if err := decoder.Decode(target); err != nil {
			t.Fatal(err)
		}
	}
	var cost struct {
		Version int      `json:"version"`
		Output  estimate `json:"output"`
		Error   string   `json:"error"`
	}
	read(&cost)
	if cost.Version != 1 || cost.Output.CostUSD != 6.2 || cost.Output.PricedAsOf != "2026-10-11" || cost.Error != "" {
		t.Fatalf("estimate response = %#v", cost)
	}
	var compared struct {
		Output struct {
			Ours struct {
				Input uint64 `json:"input_tokens"`
			} `json:"totals_ours"`
		} `json:"output"`
		Error string `json:"error"`
	}
	read(&compared)
	if compared.Output.Ours.Input != 7 || compared.Error != "" {
		t.Fatalf("comparison response = %#v", compared)
	}
	for _, expected := range []string{"invalid usage request", "unsupported usage operation"} {
		var rejected response
		read(&rejected)
		if rejected.Version != 1 || rejected.Error != expected || rejected.Output != nil {
			t.Fatalf("rejected response = %#v", rejected)
		}
	}
}
