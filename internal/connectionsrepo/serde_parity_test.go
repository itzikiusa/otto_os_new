package connectionsrepo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestConnectionRichTimestampAndSerdeParity(t *testing.T) {
	raw := `["fixture",null,"n",{"mysql":null},{},null,null,null,"dev",false,"alice","2016-12-31T23:59:60.123400Z",null]`
	var c Connection
	if e := json.Unmarshal([]byte(raw), &c); e != nil {
		t.Fatal("source positional Connection/enum/leap rejected", e)
	}
	wire, e := json.Marshal(c)
	if e != nil || !strings.Contains(string(wire), `"created_at":"2016-12-31T23:59:60.123400Z"`) {
		t.Fatal(string(wire), e)
	}
	var kind ConnectionKind
	if e = json.Unmarshal([]byte(`{"mysql":null}`), &kind); e != nil || kind != Mysql {
		t.Fatal(kind, e)
	}
	var env Environment
	if e = json.Unmarshal([]byte(`{"prod":null}`), &env); e != nil || env != Prod {
		t.Fatal(env, e)
	}
	for _, bad := range []string{`{"id":"a","id":"b","name":"n","kind":"mysql","params":{},"created_by":"u","created_at":"2026-01-01T00:00:00Z"}`, `{"ID":"a","name":"n","kind":"mysql","params":{},"created_by":"u","created_at":"2026-01-01T00:00:00Z"}`, `{"id":"a","name":"\ud800","kind":"mysql","params":{},"created_by":"u","created_at":"2026-01-01T00:00:00Z"}`, `{"id":"a","name":"n","kind":"mysql","params":{"bad":"\ud800"},"created_by":"u","created_at":"2026-01-01T00:00:00Z"}`} {
		if e = json.Unmarshal([]byte(bad), &c); e == nil {
			t.Fatal("source-invalid model accepted", bad)
		}
	}
	valid := `{"id":"a","name":"n","kind":"mysql","params":{},"created_by":"u","created_at":"2026-1-1 0:0:0Z","unknown":{"bad":"\ud800","big":1e999}}`
	if e = json.Unmarshal([]byte(valid), &c); e != nil {
		t.Fatal("relaxed serde time/unknown IgnoredAny rejected", e)
	}
}
func TestConnectionSQLLeapTimestampRoundTrip(t *testing.T) {
	r, s := fixture(t)
	v := create(t, r, profile("alice", nil))
	mustExec(t, s, `UPDATE connections SET created_at='2016-12-31T23:59:60.123400+00:00',last_opened_at='2016-12-31T23:59:60+00:00' WHERE id=?`, v.ID)
	got, e := r.Get(context.Background(), v.ID)
	if e != nil {
		t.Fatal("source SQL leap rejected", e)
	}
	wire, e := json.Marshal(got)
	if e != nil || !strings.Contains(string(wire), `"created_at":"2016-12-31T23:59:60.123400Z"`) || !strings.Contains(string(wire), `"last_opened_at":"2016-12-31T23:59:60Z"`) {
		t.Fatal(string(wire), e)
	}
}
func TestConnectionJSONColumnUsesSerdeValueRules(t *testing.T) {
	r, s := fixture(t)
	v := create(t, r, profile("alice", nil))
	for _, raw := range []string{`{"bad":"\ud800"}`, `{"big":1e999}`} {
		mustExec(t, s, `UPDATE connections SET params_json=? WHERE id=?`, raw, v.ID)
		if _, e := r.Get(context.Background(), v.ID); e == nil {
			t.Fatal("source-invalid params row accepted", raw)
		}
	}
}
