package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSubagentPrivateSidecarsBoundsAndIncrementalScanner(t *testing.T) {
	main := filepath.Join(t.TempDir(), "sid.jsonl")
	dir := SubagentsDir(main)
	if dir == nil {
		t.Fatal("dir")
	}
	os.MkdirAll(*dir, 0700)
	for name, raw := range map[string]string{"agent-a.meta.json": `{"agentType":"Explore","description":"one","toolUseId":"t1","spawnDepth":1}`, "agent-b.meta.json": `{"description":"child","parentAgentId":"a","spawnDepth":2}`} {
		os.WriteFile(filepath.Join(*dir, name), []byte(raw), 0600)
	}
	tree, err := ReadSubagentsLimited(main)
	if err != nil || len(tree) != 2 || tree[0].AgentID != "a" || tree[1].ParentAgentID == nil || *tree[1].ParentAgentID != "a" {
		t.Fatal(tree, err)
	}
	if SubagentPath(main, "../escape") != nil || SubagentPath(main, strings.Repeat("a", 100)) == nil {
		t.Fatal("id boundary")
	}
	scanner := NewSubagentScanner()
	if !scanner.Refresh(main) || !reflect.DeepEqual(tree, scanner.Tree()) || scanner.Refresh(main) {
		t.Fatal(scanner.Tree())
	}
	os.WriteFile(filepath.Join(*dir, "agent-c.meta.json"), []byte{}, 0600)
	scanner.lastWalk = time.Time{}
	scanner.Refresh(main)
	os.WriteFile(filepath.Join(*dir, "agent-c.meta.json"), []byte(`{"description":"complete"}`), 0600)
	if !scanner.Refresh(main) || len(scanner.Tree()) != 3 {
		t.Fatal(scanner.Tree())
	}
	large, err := os.Create(filepath.Join(*dir, "agent-large.meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	large.Truncate(1024*1024 + 1)
	large.Close()
	if _, err := SubagentCharge(main); err == nil {
		t.Fatal("oversized sidecar accepted")
	}
}
func TestClaudeSourceFixtureFeaturesAndCostFallback(t *testing.T) {
	records := ParseRecords([]byte("{\"type\":\"cost-state\",\"totalCostUSD\":2.5}\n{\"type\":\"cost-state\",\"totalCostUSD\":\"invalid\"}\n"))
	got := FoldClaude(records, FoldOpts{})
	if got.Stats.CostUSD == nil || *got.Stats.CostUSD != 2.5 {
		t.Fatal(got.Stats)
	}
	main := "testdata/fixtures/claude/03-agent-subagents.jsonl"
	metas := ReadSubagents(main)
	if len(metas) != 4 {
		t.Fatal(metas)
	}
	raw, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	fold := FoldClaude(ParseRecords(raw), FoldOpts{Subagents: metas})
	count := 0
	for _, turn := range fold.Turns {
		for i, b := range turn.Turn.Blocks {
			if b.Kind == "subagent" {
				count++
				if i == 0 || turn.Turn.Blocks[i-1].Kind != "tool_call" || turn.Turn.Blocks[i-1].Name != "Agent" {
					t.Fatal("misplaced")
				}
			}
		}
	}
	if count != 4 {
		t.Fatal(count)
	}
	paths, _ := filepath.Glob("testdata/fixtures/claude/*.jsonl")
	for _, path := range paths {
		raw, _ := os.ReadFile(path)
		fold := FoldClaude(ParseRecords(raw), FoldOpts{})
		if fold.Stats.UnknownRecords != 0 {
			t.Fatal(path, fold.Stats)
		}
	}
}

func TestSubagentValidSentinelFieldRemainsMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	dir := SubagentsDir(path)
	os.MkdirAll(*dir, 0700)
	os.WriteFile(filepath.Join(*dir, "agent-a.meta.json"), []byte(`{"type":"__unparseable__","description":"valid"}`), 0600)
	if got := ReadSubagents(path); len(got) != 1 || got[0].Description != "valid" {
		t.Fatal(got)
	}
}

func TestSubagentRawSymlinkParentPath(t *testing.T) {
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	child := filepath.Join(actual, "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(actual, "sid", "subagents")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-x.meta.json"), []byte(`{"description":"real raw prefix"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-x.jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := link + "/../sid.jsonl"
	rows, err := ReadSubagentsLimited(path)
	if err != nil || len(rows) != 1 || rows[0].Description != "real raw prefix" {
		t.Fatalf("raw sidecars %v %v", rows, err)
	}
	sub := SubagentPath(path, "x")
	if sub == nil {
		t.Fatal("missing path")
	}
	if _, err := os.ReadFile(*sub); err != nil {
		t.Fatal(err)
	}
}
