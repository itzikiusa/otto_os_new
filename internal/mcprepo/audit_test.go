package mcprepo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"otto/internal/mcp"
	"otto/internal/mcp/valuejson"
	"strings"
	"testing"
)

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
func TestSourceAuditArgumentStringAndDocumentCaps(t *testing.T) {
	body := strings.Repeat("x", 5000)
	input, _ := valuejson.Marshal(map[string]any{"path": "a.md", "content": body, "n": 3, "nested": []any{map[string]any{"k": strings.Repeat("é", 1500)}}})
	var result map[string]any
	if err := json.Unmarshal([]byte(CapArgsJSON(string(input))), &result); err != nil {
		t.Fatal(err)
	}
	content := result["content"].(string)
	if result["path"] != "a.md" || result["n"] != float64(3) || !strings.HasPrefix(content, strings.Repeat("x", 512)) || !strings.HasSuffix(content, strings.Repeat("x", 512)) || !strings.Contains(content, "…[truncated: 5000 chars, sha256 "+digest(body)+"]…") {
		t.Fatal("source string shape changed")
	}
	nested := result["nested"].([]any)[0].(map[string]any)["k"].(string)
	if !strings.Contains(nested, "truncated: 1500 chars") {
		t.Fatal("byte count substituted for source chars")
	}
	for _, small := range []string{`{"a":"b"}`, `not-json`, string(mustValueJSON(t, map[string]any{"a": strings.Repeat("y", 1024)}))} {
		if got := CapArgsJSON(small); got != small {
			t.Fatal("source fast/at-cap bytes changed")
		}
	}
	raw := strings.Repeat("z", 3000)
	var shaped string
	if err := json.Unmarshal([]byte(CapArgsJSON(raw)), &shaped); err != nil || !strings.Contains(shaped, "truncated: 3000 chars") {
		t.Fatal(shaped, err)
	}
	sql := ""
	for range 200 {
		sql += "-- padding\n"
	}
	sql += "\nDROP TABLE synthetic_fixture;"
	result = map[string]any{}
	input = mustValueJSON(t, map[string]any{"connection_id": "c1", "sql": sql})
	if err := json.Unmarshal([]byte(CapArgsJSON(string(input))), &result); err != nil {
		t.Fatal(err)
	}
	stored := result["sql"].(string)
	if len(stored) >= len(sql) || !strings.HasSuffix(stored, "DROP TABLE synthetic_fixture;") || !strings.Contains(stored, digest(sql)) {
		t.Fatal("padded tail disappeared")
	}
	many := make([]any, 10000)
	for i := range many {
		many[i] = fmt.Sprintf("item-%05d-%s", i, strings.Repeat("p", 900))
	}
	input = mustValueJSON(t, map[string]any{"items": many, "last": "DROP"})
	capped := CapArgsJSON(string(input))
	result = map[string]any{}
	if err := json.Unmarshal([]byte(capped), &result); err != nil {
		t.Fatal(err)
	}
	if len(capped) > 16*1024+1024 || result["_otto_truncated"] != true || result["bytes"] != float64(len(input)) || result["sha256"] != digest(string(input)) || !strings.HasPrefix(result["head"].(string), `{"items":["item-00000`) || !strings.Contains(result["tail"].(string), `"last":"DROP"`) {
		t.Fatal("source whole document marker changed")
	}
}
func mustValueJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := valuejson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestSourceSessionToolAuditRecordAndRead(t *testing.T) {
	repo := NewAudit(fixture(t))
	if err := repo.Record(bg, mcp.NewToolCall{WorkspaceID: ptr("ws"), SessionID: ptr("sess1"), Tool: "otto_db_schema", ArgsJSON: `{"connection_id":"c1"}`, OK: true, Rows: ptr(int64(7))}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Record(bg, mcp.NewToolCall{WorkspaceID: ptr("ws"), SessionID: ptr("sess1"), Tool: "otto_git_pr_review", ArgsJSON: `{"repo_id":"r1","pr_number":9}`, OK: false}); err != nil {
		t.Fatal(err)
	}
	recent, err := repo.RecentForSession(bg, "sess1", 10)
	if err != nil || len(recent) != 2 || recent[0].Tool != "otto_git_pr_review" || recent[0].OK || recent[0].Rows != nil || recent[1].Tool != "otto_db_schema" || !recent[1].OK || recent[1].Rows == nil || *recent[1].Rows != 7 {
		t.Fatal(recent, err)
	}
}
