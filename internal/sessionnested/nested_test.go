package sessionnested

import (
	"reflect"
	"testing"
	"time"
)

func TestSourceProcessParsingAndAgentRecognition(t *testing.T) {
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	rows := ParseProcessTable(" 100 1 01:02 /bin/zsh -l\n200 100 1-02:03:04 node /x/claude-code/cli.js\nbad row\n300 100 nope claude", now)
	if len(rows) != 2 || !rows[0].Started.Equal(now.Add(-62*time.Second)) || !rows[1].Started.Equal(now.Add(-(24*time.Hour + 2*time.Hour + 3*time.Minute + 4*time.Second))) {
		t.Fatal(rows)
	}
	for _, x := range []struct{ args, want string }{{"claude", "claude"}, {"/opt/codex.mjs", "codex"}, {"node --flag /x/claude-code/cli.js", "claude"}, {"bun /x/codex/dist.js", "codex"}, {"deno antigravity/foo.js", "agy"}, {"grep claude", ""}, {"vim codex.md", ""}, {"sh -c claude", ""}, {"npx -claude", ""}} {
		if got := AgentFromArgs(x.args); got != x.want {
			t.Fatalf("%q=%q want%q", x.args, got, x.want)
		}
	}
	for _, s := range []string{"", "1", "-1:01", "1:2:3:4", "x:01"} {
		if _, ok := ParsePSEtime(s); ok {
			t.Fatalf("accepted %q", s)
		}
	}
}
func TestFindNestedOldestDescendantAndMalformedCycle(t *testing.T) {
	now := time.Now()
	table := []ProcInfo{{PID: 200, PPID: 100, Started: now, Args: "zsh"}, {PID: 300, PPID: 200, Started: now.Add(-time.Minute), Args: "claude"}, {PID: 400, PPID: 300, Started: now, Args: "codex"}, {PID: 200, PPID: 400, Started: now, Args: "zsh"}, {PID: 500, PPID: 1, Started: now.Add(-time.Hour), Args: "codex"}}
	p, provider, ok := FindNestedAgent(100, table)
	if !ok || p.PID != 300 || provider != "claude" {
		t.Fatal(p, provider, ok)
	}
	if _, _, ok = FindNestedAgent(999, table); ok {
		t.Fatal("unrelated process")
	}
	if !reflect.DeepEqual(ParseProcessTable("", now), []ProcInfo{}) {
		t.Fatal("empty snapshot")
	}
}

func TestPSElapsedPreservesWideSourceUnsignedSeconds(t *testing.T) {
	age, ok := ParsePSEtime("0:10000000000")
	if !ok || age.Seconds() != 10000000000 {
		t.Fatal("source Duration narrowed to nanosecond duration", age, ok)
	}
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	rows := ParseProcessTable("+100 +1 +00:+01 claude\n101 1 0:10000000000 codex", now)
	if len(rows) != 2 || rows[0].PID != 100 || !rows[0].Started.Equal(now.Add(-time.Second)) || !rows[1].Started.Equal(time.Unix(now.Unix()-10000000000, 0)) {
		t.Fatal(rows)
	}
}
