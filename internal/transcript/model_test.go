package transcript

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTranscriptWireModelPreservesTagsAndNulls(t *testing.T) {
	block := Block{Kind: "tool_call", ID: "t1", Name: "Bash", Tool: ToolShell, Title: "ls", Input: map[string]any{"command": "ls"}}
	raw, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	value := ParseLine(string(raw)).(map[string]any)
	if value["kind"] != "tool_call" || value["tool"] != "shell" || value["result"] != nil || len(value) != 7 {
		t.Fatal(string(raw))
	}
	unavailable := Unavailable(ProviderClaude, nil, NoProviderSessionID)
	raw, err = json.Marshal(unavailable)
	if err != nil || !strings.Contains(string(raw), `"turns":[]`) || !strings.Contains(string(raw), `"subagents":[]`) || !strings.Contains(string(raw), `"unavailable_reason":"no_provider_session_id"`) {
		t.Fatal(string(raw), err)
	}
	if ToolKindForClaude("MultiEdit") != ToolEdit || ToolKindForClaude("mcp__otto__tool") != ToolMCP || ToolKindForCodexFunction("container.exec") != ToolShell || ToolKindForCodexFunction("odd__call") != ToolMCP {
		t.Fatal("classification")
	}
	id := ArtifactID(ArtifactFile, "/repo/x.md")
	if len(id) != 40 || id != ArtifactID(ArtifactFile, "/repo/x.md") || id == ArtifactID(ArtifactImage, "/repo/x.md") {
		t.Fatal(id)
	}
	usage := TurnUsage{InputTokens: ^uint64(0), OutputTokens: 1}
	usage.Add(TurnUsage{InputTokens: 1, OutputTokens: 2})
	if usage.InputTokens != ^uint64(0) || usage.OutputTokens != 3 {
		t.Fatal(usage)
	}
}
