package transcript

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGrokUsageDisjointBucketsPerModelAndSourceCost(t *testing.T) {
	line := `{"timestamp":1750000000,"params":{"sessionId":"session","_meta":{"eventId":"event","agentTimestampMs":1750000000123},"update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":9999,"apiDurationMs":200,"modelUsage":{"b":{"inputTokens":100,"cachedReadTokens":70,"cacheCreationTokens":40,"outputTokens":20,"reasoningTokens":5,"costUsdTicks":10000000000},"a":{"reasoningTokens":3}}}}}}`
	rows := ParseGrokTurnCompletedLine(line, GrokFallback{SessionID: "fallback", ProjectPath: "/repo"})
	if len(rows) != 2 || rows[0].Model != "a" || rows[1].Model != "b" || rows[1].Input != 0 || rows[1].CacheRead != 70 || rows[1].CacheWrite != 30 || rows[1].Output != 20 || *rows[1].CostUSD() != 1 || *rows[1].TimestampRFC3339() != "2025-06-15T15:06:40.123Z" || *rows[1].DurationMS != 200 || rows[0].Output != 0 || rows[0].CostUSD() != nil {
		t.Fatal(rows)
	}
	if rows[1].ParsedUsage().Output != 20 || rows[1].DedupeKey != "event|b" {
		t.Fatal(rows[1])
	}
	rows = ParseGrokTurnCompletedLine(`{"params":{"update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":"100","cachedReadTokens":"20","outputTokens":"10"}}}}`, GrokFallback{})
	if len(rows) != 1 || rows[0].Input != 80 || rows[0].SessionID != "unknown" || rows[0].TimestampMS != nil || rows[0].Model != "unknown" {
		t.Fatal(rows)
	}
	if rows := ParseGrokTurnCompletedLine(`{"params":{"update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":"0x1p+1","outputTokens":"Infinity"}}}}`, GrokFallback{}); len(rows) != 0 {
		t.Fatal(rows)
	}
}
func TestGrokPrivateHistoryPerFileDedupAndDiscovery(t *testing.T) {
	home := t.TempDir()
	session := filepath.Join(home, "sessions", "%2Frepo", "id")
	os.MkdirAll(session, 0700)
	summary := `{"info":{"id":"real","cwd":"/project"},"current_model_id":"grok"}`
	os.WriteFile(filepath.Join(session, "summary.json"), []byte(summary), 0600)
	line := `{"params":{"update":{"sessionUpdate":"turn_completed","usage":{"inputTokens":2}}}}`
	os.WriteFile(filepath.Join(session, "updates.jsonl"), []byte(line+"\n"+line+"\nmalformed\n"), 0600)
	os.WriteFile(filepath.Join(session, "usage.json"), []byte(`{"inputTokens":999999}`), 0600)
	child := filepath.Join(session, "child")
	os.MkdirAll(child, 0700)
	os.WriteFile(filepath.Join(child, "updates.jsonl"), []byte(line+"\n"), 0600)
	linked := filepath.Join(home, "sessions", "linked")
	os.Symlink(session, linked)
	files, err := DiscoverGrokUpdateFiles(home)
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	all, err := ReadGrokHome(home)
	if err != nil || len(all) != 2 {
		t.Fatal(all, err)
	}
	rows, err := ReadGrokSessionHistory(session)
	if err != nil || len(rows) != 1 || rows[0].SessionID != "real" || rows[0].ProjectPath != "/project" {
		t.Fatal(rows, err)
	}
	fallback := GrokFallbackForUpdates(filepath.Join(session, "updates.jsonl"), nil)
	if fallback.ProjectPath != "/repo" || fallback.SessionID != "id" {
		t.Fatal(fallback)
	}
}

func TestGrokMalformedAndModelMapBoundaries(t *testing.T) {
	for _, line := range []string{`not json`, `{"params":{"update":{"sessionUpdate":"other","usage":{"inputTokens":1}}}}`, `{"params":{"update":{"sessionUpdate":"turn_completed","usage":{"modelUsage":{"invalid":1},"inputTokens":999}}}}`} {
		if rows := ParseGrokTurnCompletedLine(line, GrokFallback{}); len(rows) != 0 {
			t.Fatal(rows)
		}
	}
	line := `{"timestamp":1,"_meta":{"agentTimestampMs":1234},"params":{"_meta":null,"update":{"sessionUpdate":"turn_completed","usage":{"usageIsIncomplete":true,"inputTokens":5,"cachedReadTokens":999,"cacheCreationTokens":999,"reasoningTokens":1,"apiDurationMs":3}}}}`
	rows := ParseGrokTurnCompletedLine(line, GrokFallback{})
	if len(rows) != 1 || rows[0].Input != 0 || rows[0].CacheRead != 5 || rows[0].CacheWrite != 0 || rows[0].TimestampMS == nil || *rows[0].TimestampMS != 1234 || rows[0].DurationMS == nil || *rows[0].DurationMS != 3 {
		t.Fatal(rows)
	}
}
