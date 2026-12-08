package redis

import (
	"bufio"
	"strings"
	"testing"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

func mustValue(t *testing.T, wire string) value {
	t.Helper()
	v, e := decode(bufio.NewReader(strings.NewReader(wire)))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceScopeNeverFallsBackToWrongDatabase(t *testing.T) {
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Database: ptr("5")})
	for _, tc := range []struct {
		scope string
		want  int64
	}{{"kdb:3", 3}, {"kdb:3/key:session:42", 3}, {"3", 3}, {"db:3", 3}, {"db3", 3}} {
		n, e := keyspaceFor(cfg, model.QueryRequest{Node: &tc.scope})
		if e != nil || n != tc.want {
			t.Fatal(tc, n, e)
		}
	}
	for _, scope := range []string{"sessions", "kdb:x", "kdb:-1", "db:-2", "-1"} {
		if n, e := keyspaceFor(cfg, model.QueryRequest{Node: &scope}); e == nil {
			t.Fatal("scope silently defaulted", scope, n)
		}
	}
	if n, e := keyspaceFor(cfg, model.QueryRequest{}); e != nil || n != 5 {
		t.Fatal(n, e)
	}
	cfg.Database = ptr("-1")
	if _, e := keyspaceFor(cfg, model.QueryRequest{}); e == nil {
		t.Fatal("invalid configured keyspace defaulted")
	}
}
func TestReplyShapeSourceMessagesRowsMapsAndTruncation(t *testing.T) {
	for _, tc := range []struct{ wire, message string }{{"_\r\n", "(nil)"}, {"+OK\r\n", "OK"}} {
		r := shapeReply(mustValue(t, tc.wire), 1000, model.DefaultByteBudget())
		if r.Message == nil || *r.Message != tc.message || len(r.Rows) != 1 || r.Columns[0].Name != "result" {
			t.Fatal(r)
		}
	}
	r := shapeReply(mustValue(t, "|0\r\n*2\r\n+x\r\n+y\r\n"), 1, model.DefaultByteBudget())
	if len(r.Rows) != 1 || r.Rows[0][0] != "x" || !r.Truncated || r.Columns[0].Name != "value" {
		t.Fatal(r)
	}
	r = shapeReply(mustValue(t, "%2\r\n+a\r\n:1\r\n+b\r\n:2\r\n"), 1, model.DefaultByteBudget())
	if len(r.Rows) != 1 || len(r.Columns) != 2 || r.Columns[0].Name != "key" || !r.Truncated {
		t.Fatal(r)
	}
	r = shapeReply(mustValue(t, "*1\r\n+x\r\n"), 0, model.DefaultByteBudget())
	if len(r.Rows) != 0 || !r.Truncated {
		t.Fatal("explicit zero rows lost", r)
	}
}
func TestReplyShapeSharesBytesKeepsOneAndTracksLossyCells(t *testing.T) {
	budget := model.NewByteBudget(4)
	r := shapeReply(mustValue(t, "*2\r\n+long\r\n+tail\r\n"), 100, budget)
	if len(r.Rows) != 1 || r.TruncatedReason == nil || *r.TruncatedReason != model.TruncatedBytes || !r.Truncated {
		t.Fatal(r)
	}
	r = shapeReply(mustValue(t, "*2\r\n+next\r\n+tail\r\n"), 100, budget)
	if len(r.Rows) != 1 || !r.Truncated {
		t.Fatal("batch budget reset", r)
	}
	r = shapeReply(value{kind: '*', items: []value{{kind: '*', items: []value{{kind: '$', text: []byte(strings.Repeat("x", model.MaxCellChars+3))}}}}}, 100, model.DefaultByteBudget())
	if !r.CellsTruncated || !strings.HasSuffix(r.Rows[0][0].([]any)[0].(string), "…[truncated 3 chars]") {
		t.Fatal("nested cell loss not reported")
	}
}
