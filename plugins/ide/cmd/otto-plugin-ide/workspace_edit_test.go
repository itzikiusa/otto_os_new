package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestWorkspaceEditAndLegacyOutlineOnSameStream(t *testing.T) {
	requests := strings.Join([]string{
		`{"version":1,"operation":"apply_workspace_text_edits","input":{"content":"x","edits":[{"start_line":1,"start_col":1,"end_line":1,"end_col":2,"new_text":""}]}}`,
		`{"version":1,"operation":"apply_workspace_text_edits","input":{"content":"x","edits":[]}}`,
		`{"version":1,"input":{"path":"x.md","source":"# Title"}}`,
		`{"version":2,"operation":"apply_workspace_text_edits","input":{"content":"x","edits":[]}}`,
	}, "\n") + "\n"
	expected := strings.Join([]string{
		`{"version":1,"output":{"status":"applied","content":""}}`,
		`{"version":1,"output":{"status":"invalid"}}`,
		`{"version":1,"output":[{"name":"Title","kind":"h1","line":1,"end_line":1,"children":[]}]}`,
		`{"version":1,"error":"invalid worker request"}`,
	}, "\n") + "\n"
	var output bytes.Buffer
	if err := serve(strings.NewReader(requests), &output); err != nil {
		t.Fatal(err)
	}
	if output.String() != expected {
		t.Fatalf("got %s, want %s", output.String(), expected)
	}
}
