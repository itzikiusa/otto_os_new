package product

import (
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestSourcePlannerReplySkipsBracePreamble(t *testing.T) {
	reply := "Checked `fn x() {}` and the config {\"a\": 1} first.\n{\"tasks\": [{\"title\": \"Write spec\", \"description\": \"d\"}]}"
	tasks := ParsePlannerTasks(reply)
	if len(tasks) != 1 {
		t.Fatal(tasks)
	}
	if tasks[0].Title != "Write spec" {
		t.Fatal(tasks)
	}
	if len(ParseDiscoveryTasks(reply)) != 1 {
		t.Fatal("discovery parser")
	}
	if len(ParsePlannerTasks("no json here")) != 0 {
		t.Fatal("invalid plan")
	}
}
func TestSourceDerivedStatusAllDone(t *testing.T) {
	if DerivedDiscoveryStatus([]swarmrepo.SwarmTask{{Status: "done"}, {Status: "done"}}, "running") != "done" {
		t.Fatal("not done")
	}
}
func TestSourceDerivedStatusMixedKeepsPersisted(t *testing.T) {
	if DerivedDiscoveryStatus([]swarmrepo.SwarmTask{{Status: "done"}, {Status: "in_progress"}}, "running") != "running" {
		t.Fatal("changed mixed")
	}
	if DerivedDiscoveryStatus(nil, "running") != "running" {
		t.Fatal("changed empty")
	}
}
func TestSourceDerivedStatusAnyErrorWins(t *testing.T) {
	if DerivedDiscoveryStatus([]swarmrepo.SwarmTask{{Status: "done"}, {Status: "error"}}, "running") != "error" {
		t.Fatal("error hidden")
	}
	if DerivedDiscoveryStatus([]swarmrepo.SwarmTask{{Status: "error"}}, "running") != "error" {
		t.Fatal("error hidden")
	}
}
func TestSourceParsesTaskHeadingsWithBodies(t *testing.T) {
	md := "intro line ignored\n### Task 1: Set up the database\n**Goal:** create schema\n- [ ] add migration\n- [ ] index it\n**Verify:** cargo test\n### Task 2: Wire the endpoint\n- [ ] add route\n"
	tasks := ParsePlanTasks(md)
	if len(tasks) != 2 {
		t.Fatal(tasks)
	}
	if tasks[0].Title != "Set up the database" {
		t.Fatal(tasks)
	}
	if !strings.Contains(tasks[0].Description, "create schema") {
		t.Fatal(tasks)
	}
	if !strings.Contains(tasks[0].Description, "add migration") {
		t.Fatal(tasks)
	}
	if tasks[1].Title != "Wire the endpoint" {
		t.Fatal(tasks)
	}
	if !strings.Contains(tasks[1].Description, "add route") {
		t.Fatal(tasks)
	}
}
func TestSourceStripsVariousTaskPrefixes(t *testing.T) {
	if stripTaskPrefix("Task 1: Do X") != "Do X" {
		t.Fatal("colon")
	}
	if stripTaskPrefix("Task 12 - Do Y") != "Do Y" {
		t.Fatal("hyphen")
	}
	if stripTaskPrefix("Plain heading") != "Plain heading" {
		t.Fatal("plain")
	}
	if stripTaskPrefix("Task 3. Do Z") != "Do Z" {
		t.Fatal("period")
	}
}
func TestSourceIgnoresH1AndKeepsH2H4(t *testing.T) {
	tasks := ParsePlanTasks("# Plan title\n## Phase A\n#### Subtask\n")
	if len(tasks) != 2 {
		t.Fatal(tasks)
	}
	if tasks[0].Title != "Phase A" {
		t.Fatal(tasks)
	}
	if tasks[1].Title != "Subtask" {
		t.Fatal(tasks)
	}
}
func TestSourceEmptyPlanYieldsNoTasks(t *testing.T) {
	if len(ParsePlanTasks("just some prose\nno headings here")) != 0 {
		t.Fatal("prose became tasks")
	}
}
func TestTaskParseSourceUnicodeWhitespaceAndNoExtraNormalization(t *testing.T) {
	tasks := ParsePlanTasks("##\tno heading\n## Task 1: First\r\nline one\r\n## Task 2: - Second\n## Task 3:\n")
	if len(tasks) != 3 || tasks[0].Description != "line one" || tasks[1].Title != "- Second" || tasks[2].Title != "Task 3:" {
		t.Fatal(tasks)
	}
	tasks = ParsePlannerTasks(`{"tasks":[{"title":"  Keep  ","description":" raw "},{"title":" "},{"title":3},{"title":"valid","description":7}]}`)
	if len(tasks) != 2 || tasks[0].Title != "Keep" || tasks[0].Description != " raw " || tasks[1].Description != "" {
		t.Fatal(tasks)
	}
}
