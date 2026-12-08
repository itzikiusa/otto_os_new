package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestClaudeInterleavingUsageTasksResultsAndArtifacts(t *testing.T) {
	records := ParseRecords([]byte(`{"type":"user","uuid":"u","sessionId":"s","cwd":"/repo","message":{"content":"hello"}}
{"type":"assistant","requestId":"r","message":{"id":"m","model":"claude","usage":{"input_tokens":10,"output_tokens":3},"content":[{"type":"tool_use","id":"create","name":"TaskCreate","input":{"subject":"fix"}},{"type":"thinking"}]}}
{"type":"user","toolUseResult":{"task":{"id":"7"}},"message":{"content":[{"type":"tool_result","tool_use_id":"create","content":"created"}]}}
{"type":"assistant","requestId":"r","message":{"id":"m","usage":{"input_tokens":10,"output_tokens":3},"content":[{"type":"tool_use","id":"upd","name":"TaskUpdate","input":{"taskId":"7","status":"completed"}},{"type":"tool_use","id":"write","name":"Write","input":{"file_path":"/repo/x.md","content":"x"}}]}}
{"type":"user","toolUseResult":{"filePath":"/repo/x.md","structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":1,"lines":["+x"]}]},"message":{"content":[{"type":"tool_result","tool_use_id":"write","content":"<system-reminder>keep</system-reminder>done"}]}}
{"type":"assistant","requestId":"r","message":{"id":"m2","model":"claude","usage":{"input_tokens":2,"output_tokens":4},"content":[{"type":"text","text":"See https://github.com/o/r/pull/1"}]}}
{"type":"system","subtype":"turn_duration","durationMs":150}
{"type":"future"}
`))
	folder := NewClaudeFolder(FoldOpts{Price: func(_ string, i, o, r, w uint64) float64 { return float64(i + o + r + w) }})
	for _, record := range records {
		folder.Push(record)
	}
	result := folder.Snapshot()
	if len(result.Turns) != 2 || result.Turns[1].Turn.ID != "r" || result.RecordCount != 8 || result.Stats.UnknownRecords != 1 || *result.Stats.InputTokens != 12 || *result.Stats.OutputTokens != 7 || *result.Stats.CostUSD != 19 || *result.Stats.DurationMS != 150 {
		t.Fatal(result)
	}
	if result.Turns[1].Turn.Usage.InputTokens != 12 || result.Turns[1].Turn.Usage.OutputTokens != 7 {
		t.Fatal(result.Turns[1])
	}
	if block := folder.ToolBlock("write"); block == nil || block.Result == nil || block.Result.Patch == nil {
		t.Fatal(block)
	}
	blocks := result.Turns[1].Turn.Blocks
	var taskSnapshots []Block
	for _, b := range blocks {
		if b.Kind == "tasks" {
			taskSnapshots = append(taskSnapshots, b)
		}
	}
	if len(taskSnapshots) != 2 || *taskSnapshots[0].Tasks[0].ExtID != "7" || taskSnapshots[1].Tasks[0].Status != TaskCompleted {
		t.Fatal(taskSnapshots)
	}
	if len(result.Artifacts) != 2 || !reflect.DeepEqual(folder.TurnsSince(7), result.TurnsSince(7)) {
		t.Fatal(result.Artifacts)
	}
}
func TestClaudeCopiedFixturesIncrementalAndSnapshotOwnership(t *testing.T) {
	paths, err := filepath.Glob("testdata/fixtures/claude/*.jsonl")
	if err != nil || len(paths) != 13 {
		t.Fatal(len(paths), err)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			records := ParseRecords(raw)
			whole := FoldClaude(records, FoldOpts{})
			folder := NewClaudeFolder(FoldOpts{})
			for _, r := range records {
				folder.Push(r)
			}
			if !reflect.DeepEqual(whole, folder.Snapshot()) {
				t.Fatal("incremental drift")
			}
			if len(whole.Turns) == 0 {
				t.Fatal("fixture lost")
			}
			snapshot := folder.Snapshot()
			snapshot.Turns[0].Turn.Blocks = nil
			if len(folder.Snapshot().Turns[0].Turn.Blocks) == 0 && len(whole.Turns[0].Turn.Blocks) > 0 {
				t.Fatal("snapshot aliases folder")
			}
		})
	}
}
