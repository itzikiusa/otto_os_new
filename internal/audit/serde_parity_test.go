package audit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAuditRichTimestampAndSerdeParity(t *testing.T) {
	var entry AuditEntry
	e := json.Unmarshal([]byte(`["fixture","2016-12-31T23:59:60.120Z",null,"fixture",null,null,null]`), &entry)
	if e != nil {
		t.Fatal("source positional audit/leap rejected", e)
	}
	wire, e := json.Marshal(entry)
	if e != nil || !strings.Contains(string(wire), `"ts":"2016-12-31T23:59:60.120Z"`) {
		t.Fatal(string(wire), e)
	}
	for _, bad := range []string{`{}`, `{"id":"a","ts":"2026-01-01T00:00:00Z","action":"a","action":"b"}`, `{"ID":"a","ts":"2026-01-01T00:00:00Z","action":"a"}`, `{"id":"a","ts":"2026-01-01T00:00:00Z","action":"\ud800"}`} {
		if e = json.Unmarshal([]byte(bad), &entry); e == nil {
			t.Fatal("source-invalid audit accepted", bad)
		}
	}
	var q AuditLogQuery
	if e = json.Unmarshal([]byte(`["2016-12-31T23:59:60Z",null,null,null,1,-1]`), &q); e != nil {
		t.Fatal("source positional query rejected", e)
	}
	if e = json.Unmarshal([]byte(`{"limit":1,"limit":2}`), &q); e == nil {
		t.Fatal("duplicate limit accepted")
	}
}
func TestAuditSQLLeapTimestampRoundTrip(t *testing.T) {
	r, s := fixture(t)
	if _, e := s.Writer.Exec(`INSERT INTO audit_log(id,ts,action)VALUES('leap','2016-12-31T23:59:60.123400+00:00','fixture')`); e != nil {
		t.Fatal(e)
	}
	v, e := r.Get(context.Background(), "leap")
	if e != nil {
		t.Fatal("source SQL leap rejected", e)
	}
	wire, e := json.Marshal(v)
	if e != nil || !strings.Contains(string(wire), `"ts":"2016-12-31T23:59:60.123400Z"`) {
		t.Fatal(string(wire), e)
	}
}
func TestAuditJSONColumnUsesSerdeValueRules(t *testing.T) {
	r, s := fixture(t)
	v := insert(t, r, NewAuditEntry{Action: "fixture"})
	for _, raw := range []string{`{"bad":"\ud800"}`, `{"big":1e999}`} {
		if _, e := s.Writer.Exec(`UPDATE audit_log SET detail=? WHERE id=?`, raw, v.ID); e != nil {
			t.Fatal(e)
		}
		if _, e := r.Get(context.Background(), v.ID); e == nil {
			t.Fatal("source-invalid detail row accepted", raw)
		}
	}
}
