package transcript

import (
	"reflect"
	"strings"
	"testing"
)

func TestSharedFoldResultsPagingUsageAndSubagents(t *testing.T) {
	f := newFold(ProviderClaude, FoldOpts{Price: func(_ string, i, o, r, w uint64) float64 { return float64(i + o + r + w) }, Subagents: []SubagentMeta{{AgentID: "agent", AgentType: "worker", Description: "task", ToolUseID: stringValue("call")}}})
	f.unknown("future", 0)
	u := f.newTurn("u", RoleUser, nil, nil, 1)
	a := f.newTurn("a", RoleAssistant, nil, nil, 2)
	f.pushBlock(u, Block{Kind: "text", MD: "hello"}, 1)
	f.pushToolCall(a, "call", "Agent", ToolAgent, "worker", map[string]any{}, nil, 2)
	f.attachResult("call", ToolResult{OK: true, Patch: stringValue("diff"), ImageIDs: []string{}}, 3)
	f.attachResult("call", ToolResult{OK: true, Text: stringValue("done"), Bytes: 4, ImageIDs: []string{}}, 4)
	f.usage("model", 1, 2, 3, 4)
	f.turnUsage(&a, TurnUsage{InputTokens: 1, OutputTokens: 2}, 4)
	result := f.snapshot(5)
	if result.Stats.ToolCalls != 1 || result.Stats.UnknownRecords != 1 || *result.Stats.InputTokens != 8 || *result.Stats.CostUSD != 10 || result.Turns[1].Turn.Blocks[0].Result.Patch == nil {
		t.Fatal(result)
	}
	if len(result.Turns[1].Turn.Blocks) != 2 || result.Turns[1].Turn.Blocks[1].Kind != "subagent" {
		t.Fatal(result.Turns)
	}
	page := result.Page(nil, 1, []SubagentMeta{})
	if !page.HasEarlier || page.Cursor != "2" || len(page.Turns) != 1 {
		t.Fatal(page)
	}
	before := uint64(2)
	page = result.Page(&before, 10, nil)
	if page.HasEarlier || page.Cursor != "1" || len(page.Turns) != 1 {
		t.Fatal(page)
	}
	if !reflect.DeepEqual(result.TurnsSince(4), f.turnsSince(4)) {
		t.Fatal("live delta drift")
	}
	if len(f.window(5, nil, 1, 1).Turns) != 1 {
		t.Fatal("oversized latest dropped")
	}
}
func TestFoldArtifactDedupAndPendingOnlyVisibility(t *testing.T) {
	f := newFold(ProviderClaude, FoldOpts{})
	f.unknown("future", 0)
	result := f.snapshot(1)
	if len(result.Turns) != 1 || result.Turns[0].Turn.ID != "r0" {
		t.Fatal(result)
	}
	a := f.artifact(ArtifactFile, stringValue("/repo/x.md"), nil, "a", nil)
	b := f.artifact(ArtifactFile, stringValue("/repo/x.md"), nil, "b", stringValue("later"))
	if a.ID != b.ID || len(f.artifacts) != 1 || f.artifacts[0].TurnID != "b" {
		t.Fatal(a, b)
	}
	f = newFold(ProviderClaude, FoldOpts{})
	for i := 0; i < 3; i++ {
		turn := f.newTurn(string(rune('a'+i)), RoleUser, nil, nil, uint64(i))
		f.pushBlock(turn, Block{Kind: "text", MD: strings.Repeat("x", ToolTextCap)}, uint64(i))
	}
	if got := f.window(3, nil, 3, ToolTextCap+100); len(got.Turns) != 1 {
		t.Fatal(len(got.Turns))
	}
}

func TestOwnedFinalizationPreservesSnapshotWithoutRetainingBuilder(t *testing.T) {
	records := ParseRecords([]byte("{\"type\":\"user\",\"uuid\":\"u\",\"message\":{\"content\":\"hello\"}}\n{\"type\":\"assistant\",\"requestId\":\"r\",\"message\":{\"content\":\"reply\",\"usage\":{\"input_tokens\":1}}}\n"))
	folder := NewClaudeFolder(FoldOpts{})
	for _, record := range records {
		folder.Push(record)
	}
	snapshot := folder.Snapshot()
	owned := folder.intoFolded()
	if !reflect.DeepEqual(snapshot, owned) {
		t.Fatal("owned finalization drift")
	}
	codex := NewCodexFolder(FoldOpts{})
	for _, record := range ParseRecords([]byte("{\"type\":\"event_msg\",\"payload\":{\"type\":\"token_count\",\"info\":{\"total_token_usage\":{\"input_tokens\":5,\"cached_input_tokens\":2,\"output_tokens\":1}}}}\n")) {
		codex.Push(record)
	}
	snapshot = codex.Snapshot()
	owned = codex.intoFolded()
	if !reflect.DeepEqual(snapshot, owned) {
		t.Fatal("owned token finalization drift")
	}
}

func TestFolderOwnsSuppliedSubagentMetadata(t *testing.T) {
	metas := []SubagentMeta{{AgentID: "original", ToolUseID: stringValue("call")}}
	folder := NewClaudeFolder(FoldOpts{Subagents: metas})
	metas[0].AgentID = "changed"
	*metas[0].ToolUseID = "wrong"
	folder.Push(ParseLine(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call","name":"Agent"}]}}`))
	result := folder.Snapshot()
	if !hasBlock(result, func(b Block) bool { return b.Kind == "subagent" && b.AgentID == "original" }) {
		t.Fatal(result.Turns)
	}
}
