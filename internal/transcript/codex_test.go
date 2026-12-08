package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCodexCopiedErasPrescanAndFeatures(t *testing.T) {
	for _, era := range []string{"codex-new", "codex-old"} {
		paths, _ := filepath.Glob("testdata/fixtures/" + era + "/*.jsonl")
		if len(paths) != 5 {
			t.Fatal(era, len(paths))
		}
		for _, path := range paths {
			t.Run(path, func(t *testing.T) {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				records := ParseRecords(raw)
				whole := FoldCodex(records, FoldOpts{})
				if whole.Stats.UnknownRecords != 0 || len(whole.Turns) == 0 {
					t.Fatal(whole.Stats)
				}
				folder := NewCodexFolder(FoldOpts{})
				for _, v := range records {
					folder.Prescan(v)
				}
				for _, v := range records {
					if folder.Push(v) {
						t.Fatal("prescanned refold")
					}
				}
				if !reflect.DeepEqual(folder.Snapshot(), whole) {
					t.Fatal("incremental drift")
				}
				for _, turn := range whole.Turns {
					if era == "codex-new" && !strings.HasSuffix(turn.Turn.ID, ":a") && !strings.HasSuffix(turn.Turn.ID, ":u") {
						t.Fatal(turn.Turn.ID)
					}
					if era == "codex-old" && !strings.HasPrefix(turn.Turn.ID, "r") {
						t.Fatal(turn.Turn.ID)
					}
				}
			})
		}
	}
}
func TestCodexPerTurnUsageResetAndEraRefold(t *testing.T) {
	records := ParseRecords([]byte(`{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}
{"type":"event_msg","payload":{"type":"agent_message","message":"one"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":10,"reasoning_output_tokens":2}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":10,"reasoning_output_tokens":2}}}}
{"type":"event_msg","payload":{"type":"task_started"}}
{"type":"event_msg","payload":{"type":"agent_message","message":"two"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":5,"cached_input_tokens":2,"output_tokens":2},"last_token_usage":{"input_tokens":4,"cached_input_tokens":1,"output_tokens":1}}}}
`))
	f := FoldCodex(records, FoldOpts{})
	if len(f.Turns) != 3 || f.Turns[1].Turn.Usage.InputTokens != 40 || f.Turns[1].Turn.Usage.OutputTokens != 10 || f.Turns[2].Turn.Usage.InputTokens != 3 || f.Turns[2].Turn.Usage.OutputTokens != 1 {
		t.Fatal(f.Turns)
	}
	if *f.Stats.InputTokens != 5 || *f.Stats.OutputTokens != 2 {
		t.Fatal(f.Stats)
	}
	folder := NewCodexFolder(FoldOpts{})
	folder.Push(ParseLine(`{"type":"session_meta","payload":{}}`))
	if !folder.Push(ParseLine(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t","item":{"type":"Reasoning"}}}`)) {
		t.Fatal("era flip not reported")
	}
	if name := ModelName(map[string]any{"name": "", "id": "id", "slug": "slug"}); name == nil || *name != "id" {
		t.Fatal(name)
	}
}
func TestCodexOldPatchEnrichmentAndNewDuplicateSuppression(t *testing.T) {
	records := ParseRecords([]byte(`{"type":"response_item","payload":{"type":"function_call","name":"apply_patch","call_id":"p","arguments":"{\"input\":\"*** Update File: /x.md\"}"}}
{"type":"event_msg","payload":{"type":"patch_apply_end","call_id":"p","success":true,"changes":{"/x.md":{"type":"update","unified_diff":"@@ diff"}}}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"p","output":"Process exited with code 1\nfailed"}}
`))
	folder := NewCodexFolder(FoldOpts{})
	for _, v := range records {
		folder.Push(v)
	}
	b := folder.ToolBlock("p")
	if b == nil || b.Result == nil || b.Result.OK || b.Result.Patch == nil || *b.Result.FilePath != "/x.md" {
		t.Fatal(b)
	}
	records = ParseRecords([]byte(`{"type":"response_item","payload":{"type":"message","role":"assistant","content":"duplicate"}}
{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t","item":{"type":"AgentMessage","content":"visible"}}}
`))
	f := FoldCodex(records, FoldOpts{})
	if len(f.Turns) != 1 || len(f.Turns[0].Turn.Blocks) != 1 || f.Turns[0].Turn.Blocks[0].MD != "visible" {
		t.Fatal(f.Turns)
	}
}
