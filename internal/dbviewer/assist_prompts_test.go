package dbviewer

import (
	"strings"
	"testing"
)

func TestAssistPromptSourceModesAndFiles(t *testing.T) {
	for _, mode := range []string{"nl", "ask", "investigate"} {
		p := BuildAssistPrompt("shop_db", "mysql", "shop", "top customers by spend", mode)
		for _, part := range []string{"OTTO_TASK: db_assist", "SCHEMA.md", "./q '<read-only SQL>'", "ANSWER.sql", "NOTE.txt", "top customers by spend", "(mysql)"} {
			if !strings.Contains(p, part) {
				t.Fatal(mode, part)
			}
		}
		if strings.Contains(p, "RESULT.md") != (mode == "investigate") {
			t.Fatal(mode, p)
		}
	}
	for _, c := range []struct{ mode, want string }{{"", "nl"}, {"nl", "nl"}, {"ask", "ask"}, {"investigate", "investigate"}, {"weird", "nl"}, {"ASK", "nl"}} {
		if got := NormalizeAssistMode(c.mode); got != c.want {
			t.Fatal(c, got)
		}
	}
	md := BuildAssistContext("shop_db", "mysql", "shop", "count orders", "nl")
	for _, part := range []string{"Connection: shop_db", "Engine: mysql", "Active database: shop", "count orders", "./q", "ANSWER.sql"} {
		if !strings.Contains(md, part) {
			t.Fatal(part, md)
		}
	}
	for _, c := range []struct{ node, want string }{{"db:shop/table:orders", "shop"}, {"player_details", "player_details"}, {"", "(default)"}, {"kdb:3", "kdb:3"}} {
		node := c.node
		if got := AssistNodeLabel(&node); got != c.want {
			t.Fatal(got, c.want)
		}
	}
	if AssistNodeLabel(nil) != "(default)" {
		t.Fatal("nil node")
	}
	if got := AssistFirstLine("\n\n  a note  \nmore"); got != "a note" {
		t.Fatal(got)
	}
	if got := AssistFirstLine(" \n"); got != "Done." {
		t.Fatal(got)
	}
	if got := BuildAssistResult("private fixture"); got != "# Statement + result under examination\n\nprivate fixture\n\nExamine this and write a refined/follow-up query to `ANSWER.sql`.\n" {
		t.Fatal(got)
	}
}
func TestAssistQScriptSourceBodyWithoutExecutingHostCommands(t *testing.T) {
	q := BuildAssistQScript(7700, "aid-fixture", "synthetic-key")
	for _, part := range []string{"#!/usr/bin/env bash\n", "http://127.0.0.1:7700", `AID="aid-fixture"`, `KEY="synthetic-key"`, "/api/v1/db-assist/$AID/query", "x-assist-key: $KEY", `SQL="$*"`, `jq -Rs '{sql: .}'`, "python3", `curl -s -X POST`} {
		if !strings.Contains(q, part) {
			t.Fatal(part)
		}
	}
	if !strings.Contains(AssistSummaryPrompt(), "SUMMARY.md") {
		t.Fatal("summary")
	}
	// Template replacement must never interpret placeholder-looking question text.
	if got := BuildAssistPrompt("c", "redis", "db0", "{task} {engine}", "ask"); !strings.Contains(got, "Question: {task} {engine}\n") {
		t.Fatal(got)
	}
}
