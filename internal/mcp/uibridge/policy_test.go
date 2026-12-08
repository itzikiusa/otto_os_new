package uibridge

import (
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/mcp/uicommands"
	"otto/internal/orderedjson"
	"strings"
	"testing"
	"time"
)

func val(t *testing.T, s string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(s))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func sp(s string) *string { return &s }
func doc(id, user, device, window string, pane Pane, module string) DocInfo {
	return DocInfo{ConnID: id, UserID: user, ClientID: device, WindowID: window, Pane: pane, Module: module, Visible: true, Capabilities: map[string]bool{"open": true, "state": true, "db_run_query": true}}
}
func TestSourcePickRankingAndIsolation(t *testing.T) {
	main := doc("main", "u", "dev", "w", Main, "agents")
	side := doc("side", "u", "dev", "w", Side, "connections")
	if p := Pick([]DocInfo{main, side}, "u", sp("dev"), "connections", "db_run_query"); p.Kind != Direct || p.ConnID != "side" {
		t.Fatal(p)
	}
	a := main
	a.ConnID = "a"
	a.WindowID = "wa"
	a.Activity = 5
	b := main
	b.ConnID = "b"
	b.WindowID = "wb"
	b.Focused = true
	if p := Pick([]DocInfo{a, b}, "u", sp("dev"), "connections", "db_run_query"); p.Kind != Open || p.ConnID != "b" || p.WindowID != "wb" {
		t.Fatal(p)
	}
	a = side
	a.ConnID = "a"
	a.Visible = false
	a.Activity = 100
	b = side
	b.ConnID = "b"
	b.Activity = 1
	c := side
	c.ConnID = "c"
	c.Activity = 2
	if p := Pick([]DocInfo{a, b, c}, "u", sp("dev"), "connections", "db_run_query"); p.ConnID != "c" {
		t.Fatal(p)
	}
	b.Focused = true
	if p := Pick([]DocInfo{a, b, c}, "u", sp("dev"), "connections", "db_run_query"); p.ConnID != "b" {
		t.Fatal(p)
	}
	theirs := side
	theirs.UserID = "other"
	for _, device := range []*string{sp("dev"), nil} {
		if p := Pick([]DocInfo{theirs}, "u", device, "connections", "db_run_query"); p.Kind != None {
			t.Fatal("crossed user", p)
		}
	}
	if p := Pick([]DocInfo{side, main}, "u", sp("dev"), "shell", "state"); p.ConnID != "main" {
		t.Fatal(p)
	}
	side.Focused = true
	if p := Pick([]DocInfo{side, main}, "u", sp("dev"), "shell", "state"); p.ConnID != "side" {
		t.Fatal(p)
	}
	main.Capabilities = nil
	side.Capabilities = nil
	if p := Pick([]DocInfo{side, main}, "u", nil, "shell", "state"); p.Kind != None {
		t.Fatal(p)
	}
	if p := Pick([]DocInfo{doc("a", "u", "x", "w", Main, "agents")}, "u", nil, "connections", "db_run_query"); p.Kind != Open {
		t.Fatal(p)
	}
	// Source max_by_key chooses the last entry on exact ties; no invented ID tie breaker.
	a = doc("z", "u", "dev", "w", Main, "connections")
	b = a
	b.ConnID = "a"
	if p := Pick([]DocInfo{a, b}, "u", nil, "connections", "db_run_query"); p.ConnID != "a" {
		t.Fatal(p)
	}
}
func TestSourceDeviceFallbackAndOpenedTarget(t *testing.T) {
	elsewhere := doc("phone", "u", "phone", "wp", Main, "connections")
	elsewhere.Focused = true
	local := doc("laptop", "u", "laptop", "wl", Main, "agents")
	if p := Pick([]DocInfo{local, elsewhere}, "u", sp("laptop"), "connections", "db_run_query"); p.Kind != Open || p.ConnID != "laptop" {
		t.Fatal(p)
	}
	if p := Pick([]DocInfo{elsewhere}, "u", sp("laptop"), "connections", "db_run_query"); p.Kind != Direct || p.ConnID != "phone" {
		t.Fatal(p)
	}
	elsewhere.Focused = false
	if p := Pick([]DocInfo{elsewhere}, "u", sp("laptop"), "connections", "db_run_query"); p.Kind != None {
		t.Fatal(p)
	}
	elsewhere.Focused = true
	elsewhere.Module = "git"
	if p := Pick([]DocInfo{elsewhere}, "u", sp("laptop"), "connections", "db_run_query"); p.Kind != None {
		t.Fatal(p)
	}
	old := doc("old", "u", "dev", "w", Side, "connections")
	delete(old.Capabilities, "db_run_query")
	main := doc("main", "u", "dev", "w", Main, "agents")
	if p := Pick([]DocInfo{old, main}, "u", sp("dev"), "connections", "db_run_query"); p.Kind != Open {
		t.Fatal(p)
	}
	if OpenedTarget([]DocInfo{old, main}, "u", "w", "connections", "db_run_query") != nil {
		t.Fatal("stale document chosen")
	}
	main.Capabilities = nil
	if p := Pick([]DocInfo{old, main}, "u", nil, "connections", "db_run_query"); p.Kind != None {
		t.Fatal(p)
	}
	side := doc("side", "u", "dev", "w1", Side, "connections")
	other := doc("other", "u", "dev", "w2", Main, "connections")
	docs := []DocInfo{main, side, other}
	if got := OpenedTarget(docs, "u", "w1", "connections", "db_run_query"); got == nil || *got != "side" {
		t.Fatal(got)
	}
	for _, tt := range []struct{ user, window string }{{"u", "w9"}, {"x", "w1"}} {
		if OpenedTarget(docs, tt.user, tt.window, "connections", "db_run_query") != nil {
			t.Fatal("wrong owner/window")
		}
	}
	side.WindowID = "popout"
	side.HostWindowID = sp("w1")
	if got := OpenedTarget([]DocInfo{side}, "u", "w1", "connections", "db_run_query"); got == nil || *got != "side" {
		t.Fatal("side pane host not matched")
	}
}
func TestSourceGrantTableAndQuietPeriod(t *testing.T) {
	for _, s := range []string{`{}`, `null`, `{"ui_control":{"enabled":"yes"}}`, `{"ui_control":true}`} {
		if GrantState(val(t, s)) != nil {
			t.Fatal(s)
		}
	}
	now, _ := chronotime.ParseRFC3339("2026-10-23T12:00:00Z")
	for _, enabled := range []bool{true, false} {
		rec := GrantRecord(enabled, "alice", now)
		g := GrantState(rec)
		if g == nil || *g != enabled {
			t.Fatal(g)
		}
		grant, _ := rec.Get("ui_control")
		by, _ := grant.(*orderedjson.Object).Get("granted_by")
		if by != "alice" {
			t.Fatal(by)
		}
		if RecentlyDenied(rec, now) != !enabled {
			t.Fatal("quiet state")
		}
	}
	denied := GrantRecord(false, "alice", now)
	for seconds, want := range map[int64]bool{-1: true, 0: true, 59: true, 60: false, 61: false} {
		d, _ := chronotime.DeltaSeconds(seconds)
		at, _ := now.CheckedAdd(d)
		if got := RecentlyDenied(denied, at); got != want {
			t.Fatalf("age%d %v", seconds, got)
		}
	}
	if RecentlyDenied(val(t, `{"ui_control":{"enabled":false}}`), now) {
		t.Fatal("missing timestamp")
	}
}
func TestSourceRowsRedactionVisibilityAndOwnedOrder(t *testing.T) {
	rows := make([]any, 250)
	for i := range rows {
		rows[i] = []any{i}
	}
	o := orderedjson.New()
	o.Set("z_rows", rows)
	o.Set("note", "key AKIAIOSFODNN7EXAMPLE")
	o.Set("password", "synthetic-only")
	o.Set("a", []any{1})
	shaped := ShapeResult(o).(*orderedjson.Object)
	r, _ := shaped.Get("z_rows")
	if len(r.([]any)) != 200 {
		t.Fatal("rows")
	}
	mark, _ := shaped.Get("z_rows_truncated")
	if mark != 250 {
		t.Fatal(mark)
	}
	note, _ := shaped.Get("note")
	if strings.Contains(note.(string), "AKIAIOSFODNN7EXAMPLE") {
		t.Fatal("secret leaked")
	}
	password, _ := shaped.Get("password")
	if password != "[redacted]" {
		t.Fatal("key redaction")
	}
	if _, ok := shaped.Get("a_truncated"); ok {
		t.Fatal("false marker")
	}
	if original, _ := o.Get("z_rows"); len(original.([]any)) != 250 {
		t.Fatal("mutated input")
	}
	o.Set("z_rows_truncated", nil)
	if mark, ok := ShapeResult(o).(*orderedjson.Object).Get("z_rows_truncated"); !ok || mark != nil {
		t.Fatal("source existing marker overwritten")
	}
	visible := WithVisibility(val(t, `{"a":1,"ui_visible":false,"z":2}`), true)
	raw, _ := orderedjson.Marshal(visible)
	if string(raw) != `{"a":1,"ui_visible":true,"z":2}` {
		t.Fatal(string(raw))
	}
	raw, _ = orderedjson.Marshal(WithVisibility(json.Number("5"), false))
	if string(raw) != `{"ui_visible":false,"result":5}` {
		t.Fatal(string(raw))
	}
}
func TestSourceDeadlineAndErrorCodes(t *testing.T) {
	run := uicommands.Get("db_run_query")
	for raw, want := range map[string]time.Duration{`{}`: time.Duration(run.TimeoutMS) * time.Millisecond, `{"timeout_ms":60000}`: 75 * time.Second, `{"timeout_ms":1000}`: time.Duration(run.TimeoutMS) * time.Millisecond, `{"timeout_ms":105000}`: 120 * time.Second, `{"timeout_ms":18446744073709551615}`: 120 * time.Second, `{"timeout_ms":60000.0}`: time.Duration(run.TimeoutMS) * time.Millisecond} {
		if got := DeadlineFor(*run, val(t, raw)); got != want {
			t.Fatalf("%s %v want%v", raw, got, want)
		}
	}
	state := uicommands.Get("state")
	if DeadlineFor(*state, val(t, `{"timeout_ms":90000}`)) != time.Duration(state.TimeoutMS)*time.Millisecond {
		t.Fatal("stray timeout")
	}
	dispatch := time.Now()
	if got := ExtendedDeadline(dispatch.Add(100*time.Second), dispatch, dispatch.Add(120*time.Second)); !got.Equal(dispatch.Add(150 * time.Second)) {
		t.Fatal(got)
	}
	if got := ExtendedDeadline(dispatch, dispatch, dispatch.Add(170*time.Second)); !got.Equal(dispatch.Add(170 * time.Second)) {
		t.Fatal("shortened current")
	}
	for _, code := range []string{"cancelled_by_user", "invalid_args", "not_found", "forbidden"} {
		if NormalizeCode(code) != code {
			t.Fatal(code)
		}
	}
	for _, code := range []string{"pending_grant", "boom", "timeout"} {
		if NormalizeCode(code) != "failed" {
			t.Fatal(code)
		}
	}
}
func TestSourceClientFrames(t *testing.T) {
	for _, raw := range []string{`{"type":"hello","client_id":"c","window_id":"w","pane":"side","host_window_id":"h","route":"database","module":"connections","focused":true,"visible":true,"capabilities":["db_run_query"]}`, `{"type":"presence","route":"git","module":"git","focused":false,"visible":true}`, `{"type":"presence"}`, `{"type":"hello","client_id":"c","window_id":"w","pane":"main"}`} {
		if ParseClientFrame(raw) == nil {
			t.Fatal("rejected valid frame")
		}
	}
	for _, raw := range []string{`{"type":"subscribe","x":1}`, `not json`, `{"type":"hello","client_id":"c","window_id":"w","pane":"top"}`, `{"type":"hello","client_id":"","window_id":"w","pane":"main"}`, `{"type":"presence","focused":"yes"}`, `{"type":"hello","client_id":"c\n","window_id":"w","pane":"main"}`, `{"type":"presence","route":null}`, `{"type":"presence","focused":true,"focused":false}`, `{"type":"hello","client_id":"c","client_id":"z","window_id":"w","pane":"main"}`, `{"type":"presence","route":"` + strings.Repeat("a", MaxClientFrame) + `"}`, `{"type":"hello","client_id":"` + strings.Repeat("c", 200) + `","window_id":"w","pane":"main"}`, `{"type":"hello","client_id":"` + strings.Repeat("😀", 33) + `","window_id":"w","pane":"main"}`} {
		if ParseClientFrame(raw) != nil {
			t.Fatal("accepted malformed/bounded frame")
		}
	}
}

func TestClientFrameCapabilityAndByteBoundaries(t *testing.T) {
	for _, n := range []int{1024, 1025} {
		caps := make([]string, n)
		raw, _ := json.Marshal(map[string]any{"type": "hello", "client_id": strings.Repeat("😀", 32), "window_id": "w", "pane": "main", "capabilities": caps})
		if accepted := ParseClientFrame(string(raw)) != nil; accepted != (n == 1024) {
			t.Fatalf("capabilities%d accepted%v", n, accepted)
		}
	}
	for _, raw := range []string{`{"type":"hello","client_id":"c","window_id":"w","pane":"main","host_window_id":""}`, `{"type":"hello","client_id":"c","window_id":"w","pane":"main","capabilities":[""]}`, `{"type":"presence","route":"` + strings.Repeat("x", 2048) + `"}`} {
		if ParseClientFrame(raw) == nil {
			t.Fatal("source boundary rejected")
		}
	}
	for _, raw := range []string{`{"type":"presence","route":"` + strings.Repeat("x", 2049) + `"}`, `{"type":"hello","client_id":"c","window_id":"w","pane":"main","capabilities":["\u0085"]}`} {
		if ParseClientFrame(raw) != nil {
			t.Fatal("source boundary accepted")
		}
	}
}
