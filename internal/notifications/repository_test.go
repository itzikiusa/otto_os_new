package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mattn/go-sqlite3"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func fixture(t *testing.T) (*Repo, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	r, e := New(s)
	if e != nil {
		t.Fatal(e)
	}
	return r, s
}
func input(title string, key, user *string) NewNotice {
	return NewNotice{Kind: events.NoticeKindSystem, Severity: events.NoticeSeverityInfo, Title: title, Body: "body of " + title, SourceKey: key, UserID: user}
}
func ptr(s string) *string { return &s }
func mustCreate(t *testing.T, r *Repo, n NewNotice) Notice {
	t.Helper()
	v, e := r.Create(context.Background(), n)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustGet(t *testing.T, r *Repo, id string) Notice {
	t.Helper()
	v, e := r.Get(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func count(t *testing.T, r *Repo, a Access) int64 {
	t.Helper()
	v, e := r.UnreadCount(context.Background(), a)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceDedupeIsPerOwnerAndRefreshResetsRead(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	a := mustCreate(t, r, input("a", ptr("k"), nil))
	if e := r.MarkRead(ctx, a.ID, Access{}); e != nil {
		t.Fatal(e)
	}
	again := mustCreate(t, r, input("a2", ptr("k"), nil))
	if again.ID != a.ID {
		t.Fatal("global key refreshed in place")
	}
	if again.Read {
		t.Fatal("refresh resets read")
	}
	if again.Title != "a2" {
		t.Fatal(again)
	}
	mine := mustCreate(t, r, input("m", ptr("k"), ptr("u1")))
	if mine.ID == a.ID {
		t.Fatal("different owner")
	}
	fresh := mustCreate(t, r, input("n", nil, nil))
	fresh2 := mustCreate(t, r, input("n", nil, nil))
	if fresh.ID == fresh2.ID {
		t.Fatal("no key always new")
	}
}
func TestSourceConcurrentCreatesOfOneKeyDedupeAtomically(t *testing.T) {
	r, s := fixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var u *string
			if i%2 != 0 {
				u = ptr("u1")
			}
			_, e := r.Create(context.Background(), input(fmt.Sprintf("t%d", i), ptr("same"), u))
			errs <- e
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	var n int
	if e := s.Reader.QueryRow("SELECT COUNT(*) FROM notifications WHERE source_key='same'").Scan(&n); e != nil {
		t.Fatal(e)
	}
	if n != 2 {
		t.Fatal(n)
	}
}
func TestSourceListScopesAndOrdersNewestFirst(t *testing.T) {
	r, _ := fixture(t)
	g1 := mustCreate(t, r, input("g1", nil, nil))
	u1 := mustCreate(t, r, input("u1", nil, ptr("u1")))
	mustCreate(t, r, input("u2", nil, ptr("u2")))
	g2 := mustCreate(t, r, input("g2", nil, nil))
	u1b := mustCreate(t, r, input("u1b", nil, ptr("u1")))
	ids := func(limit int64, a Access) []string {
		v, e := r.List(context.Background(), limit, a)
		if e != nil {
			t.Fatal(e)
		}
		out := []string{}
		for _, n := range v {
			out = append(out, n.ID)
		}
		return out
	}
	if got := ids(10, Access{ptr("u1")}); !reflect.DeepEqual(got, []string{u1b.ID, g2.ID, u1.ID, g1.ID}) {
		t.Fatal(got)
	}
	if got := ids(2, Access{ptr("u1")}); !reflect.DeepEqual(got, []string{u1b.ID, g2.ID}) {
		t.Fatal(got)
	}
	if len(ids(10, Access{})) != 5 {
		t.Fatal("all count")
	}
}
func TestSourceUnreadAndMutationsRespectOwnership(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	g := mustCreate(t, r, input("g", nil, nil))
	m := mustCreate(t, r, input("m", nil, ptr("u1")))
	o := mustCreate(t, r, input("o", nil, ptr("u2")))
	a := Access{ptr("u1")}
	if count(t, r, a) != 1 {
		t.Fatal("global excluded")
	}
	if count(t, r, Access{}) != 3 {
		t.Fatal("all")
	}
	for _, id := range []string{g.ID, o.ID} {
		if e := r.MarkRead(ctx, id, a); e != nil {
			t.Fatal(e)
		}
	}
	if mustGet(t, r, g.ID).Read {
		t.Fatal("global flipped")
	}
	if mustGet(t, r, o.ID).Read {
		t.Fatal("foreign flipped")
	}
	if e := r.MarkAllRead(ctx, a); e != nil {
		t.Fatal(e)
	}
	if !mustGet(t, r, m.ID).Read {
		t.Fatal("own unread")
	}
	if count(t, r, Access{}) != 2 {
		t.Fatal("all unread")
	}
	if e := r.Dismiss(ctx, g.ID, a); e != nil {
		t.Fatal(e)
	}
	mustGet(t, r, g.ID)
	if e := r.Clear(ctx, a); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Get(ctx, m.ID); e == nil {
		t.Fatal("own survives")
	}
	mustGet(t, r, o.ID)
}
func TestSourceBulkReadAndDismissAreOneStatementAndOwned(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	g := mustCreate(t, r, input("g", nil, nil))
	m1 := mustCreate(t, r, input("m1", nil, ptr("u1")))
	m2 := mustCreate(t, r, input("m2", nil, ptr("u1")))
	o := mustCreate(t, r, input("o", nil, ptr("u2")))
	a := Access{ptr("u1")}
	ids := []string{g.ID, m1.ID, m2.ID, o.ID}
	var statements int
	hook := func() {
		conn, e := s.Writer.Conn(ctx)
		if e != nil {
			t.Fatal(e)
		}
		e = conn.Raw(func(v any) error {
			v.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, x, y, z string) int {
				if (op == sqlite3.SQLITE_UPDATE || op == sqlite3.SQLITE_DELETE) && x == "notifications" {
					statements++
				}
				return sqlite3.SQLITE_OK
			})
			return nil
		})
		conn.Close()
		if e != nil {
			t.Fatal(e)
		}
	}
	hook()
	n, e := r.MarkManyRead(ctx, ids, a)
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	if statements != 1 {
		t.Fatal("batch statement count", statements)
	}
	if !mustGet(t, r, m1.ID).Read {
		t.Fatal("m1")
	}
	if !mustGet(t, r, m2.ID).Read {
		t.Fatal("m2")
	}
	if mustGet(t, r, g.ID).Read {
		t.Fatal("global")
	}
	if mustGet(t, r, o.ID).Read {
		t.Fatal("foreign")
	}
	n, e = r.MarkManyRead(ctx, ids, a)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
	n, e = r.MarkManyRead(ctx, nil, a)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
	statements = 0
	n, e = r.DismissMany(ctx, ids, a)
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	if statements != 1 {
		t.Fatal(statements)
	}
	mustGet(t, r, g.ID)
	mustGet(t, r, o.ID)
	n, e = r.DismissMany(ctx, ids, Access{})
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	if _, e = r.Get(ctx, g.ID); e == nil {
		t.Fatal("global remains")
	}
}
func TestSourceHotQueriesUseIndexes(t *testing.T) {
	_, s := fixture(t)
	plan := func(q string) string {
		rows, e := s.Reader.Query("EXPLAIN QUERY PLAN " + q)
		if e != nil {
			t.Fatal(e)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var a, b, c int
			var d string
			if e := rows.Scan(&a, &b, &c, &d); e != nil {
				t.Fatal(e)
			}
			out = append(out, d)
		}
		if e := rows.Err(); e != nil {
			t.Fatal(e)
		}
		return strings.Join(out, " | ")
	}
	p := plan("SELECT * FROM (SELECT * FROM notifications WHERE user_id IS NULL ORDER BY created_at DESC,id DESC LIMIT 300) UNION ALL SELECT * FROM (SELECT * FROM notifications WHERE user_id='u1' ORDER BY created_at DESC,id DESC LIMIT 300) ORDER BY created_at DESC,id DESC LIMIT 300")
	if !strings.Contains(p, "idx_notifications_user_created") {
		t.Fatal(p)
	}
	if strings.Contains(p, "MULTI-INDEX OR") {
		t.Fatal(p)
	}
	if strings.Contains(p, "SCAN notifications") {
		t.Fatal(p)
	}
	p = plan("SELECT COUNT(*) FROM notifications WHERE read=0 AND user_id='u1'")
	if !strings.Contains(p, "idx_notifications_unread") {
		t.Fatal(p)
	}
}
func TestSettingsAndServiceDurability(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	v, e := r.GetSettings(ctx)
	if e != nil || v != DefaultSettings() {
		t.Fatal(v, e)
	}
	var legacy NotificationSettings
	if e = json.Unmarshal([]byte(`{"expiry_threshold_days":9,"native_enabled":false,"session_events":true}`), &legacy); e != nil || !legacy.NativeOnWaiting {
		t.Fatal(legacy, e)
	}
	if _, e = r.PutSettings(ctx, legacy); e != nil {
		t.Fatal(e)
	}
	v, e = r.GetSettings(ctx)
	if e != nil || v != legacy {
		t.Fatal(v, e)
	}
	for _, raw := range []string{`{}`, `{"expiry_threshold_days":-1,"native_enabled":true,"session_events":true}`, `{"expiry_threshold_days":1,"native_enabled":null,"session_events":true}`} {
		if e = json.Unmarshal([]byte(raw), &v); e == nil {
			t.Fatal("accepted", raw)
		}
	}
	bus, _ := events.NewBus(8)
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	svc, e := NewService(r, bus)
	if e != nil {
		t.Fatal(e)
	}
	n, e := svc.Create(ctx, input("persist", nil, ptr("u")))
	if e != nil {
		t.Fatal(e)
	}
	ev, e := sub.Recv(ctx)
	if e != nil {
		t.Fatal(e)
	}
	notification, ok := ev.(events.Notification)
	if !ok || notification.Notice.ID != n.ID || notification.UserID == nil || *notification.UserID != "u" {
		t.Fatal(ev)
	}
	bus.Close()
	if _, e = svc.Create(ctx, input("closed bus", nil, nil)); e != nil {
		t.Fatal(e)
	}
	if e = s.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE notification_settings SET settings_json='{}'")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetSettings(ctx); e == nil {
		t.Fatal("corrupt settings silently defaulted")
	}
	_, e = r.Get(ctx, "missing")
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.NotFound {
		t.Fatal(e)
	}
}

func TestNotificationEventSourceChronoRangeAndPrecision(t *testing.T) {
	for _, stamp := range []string{"2026-01-01T00:00:00.000000100Z", "2016-12-31T23:59:60.123Z", "+10000-01-01T00:00:00Z"} {
		t.Run(stamp, func(t *testing.T) {
			raw := []byte(`{"id":"n","created_at":"` + stamp + `","read":false,"kind":"system","severity":"info","title":"t","body":"b","source_key":null,"action":null}`)
			var v events.NotificationRecord
			if e := json.Unmarshal(raw, &v); e != nil {
				t.Fatal(e)
			}
			b, e := json.Marshal(v)
			if e != nil {
				t.Fatal(e)
			}
			if !strings.Contains(string(b), `"created_at":"`+stamp+`"`) {
				t.Fatalf("source Chrono identity lost: %s", b)
			}
		})
	}
}
func TestDedupePreservesExistingEmptyID(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	v := mustCreate(t, r, input("first", ptr("k"), nil))
	if e := s.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.Exec("UPDATE notifications SET id='' WHERE id=?", v.ID); return e }); e != nil {
		t.Fatal(e)
	}
	next := mustCreate(t, r, input("second", ptr("k"), nil))
	if next.ID != "" {
		t.Fatal("source refreshes existing empty ID", next.ID)
	}
}
func TestNoticeDomainSerde(t *testing.T) {
	raw := `{"id":"n","created_at":"2016-12-31T23:59:60Z","read":true,"kind":{"system":null},"severity":"info","title":"t","body":"b"}`
	var v Notice
	if e := json.Unmarshal([]byte(raw), &v); e != nil {
		t.Fatal(e)
	}
	if v.SourceKey != nil || v.Action != nil || !v.CreatedAt.LeapSecond() {
		t.Fatal(v)
	}
	b, e := json.Marshal(v)
	if e != nil || !strings.Contains(string(b), `"source_key":null,"action":null`) {
		t.Fatal(string(b), e)
	}
	for _, bad := range []string{`{}`, `{"id":"n","id":"m","created_at":"2026-01-01T00:00:00Z","read":false,"kind":"system","severity":"info","title":"t","body":"b"}`, `{"id":"n","created_at":"2026-01-01T00:00:00Z","read":false,"kind":"system","severity":"info","title":"t","body":"b","action":{"type":"open_url","url":"a","url":"b"}}`} {
		if e := json.Unmarshal([]byte(bad), &v); e == nil {
			t.Fatal("accepted invalid domain", bad)
		}
	}
}

func TestStoredRowsActionsSettingsAndMissingMutations(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	action := events.NoticeAction{Kind: events.NoticeActionOpenRoute, Route: "loops/x", WorkspaceID: ptr("w")}
	new := input("action", nil, ptr("u"))
	new.Action = &action
	v := mustCreate(t, r, new)
	if v.Action == nil || v.Action.Route != "loops/x" || v.Action.WorkspaceID == nil || *v.Action.WorkspaceID != "w" {
		t.Fatal(v)
	}
	write := func(q string, args ...any) {
		t.Helper()
		if e := s.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.Exec(q, args...); return e }); e != nil {
			t.Fatal(e)
		}
	}
	write("UPDATE notifications SET created_at='2016-12-31T23:59:60.123Z',read=7 WHERE id=?", v.ID)
	got := mustGet(t, r, v.ID)
	if !got.Read || !got.CreatedAt.LeapSecond() {
		t.Fatal(got)
	}
	for _, a := range []Access{{}, {ptr("u")}} {
		if e := r.MarkRead(ctx, "absent", a); e != nil {
			t.Fatal(e)
		}
		if e := r.Dismiss(ctx, "absent", a); e != nil {
			t.Fatal(e)
		}
		n, e := r.DismissMany(ctx, nil, a)
		if e != nil || n != 0 {
			t.Fatal(n, e)
		}
	}
	write("UPDATE notifications SET action_json=? WHERE id=?", `{"type":"open_url","url":"x","unused":"\ud800"}`, v.ID)
	var ce core.Error
	if _, e := r.Get(ctx, v.ID); !errors.As(e, &ce) || ce.Kind != core.Internal || !strings.HasPrefix(ce.Detail, "bad notice action:") {
		t.Fatal(e)
	}
	write("UPDATE notifications SET action_json=NULL,created_at='bad' WHERE id=?", v.ID)
	if _, e := r.Get(ctx, v.ID); !errors.As(e, &ce) || ce.Kind != core.Internal || !strings.HasPrefix(ce.Detail, "bad timestamp 'bad':") {
		t.Fatal(e)
	}
	if e := r.Clear(ctx, Access{}); e != nil {
		t.Fatal(e)
	}
	rows, e := r.List(ctx, -1, Access{})
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	var settings NotificationSettings
	for _, raw := range []string{`{"expiry_threshold_days":0,"native_enabled":false,"session_events":false,"unused":"\ud800"}`, `[0,false,false]`} {
		if e := json.Unmarshal([]byte(raw), &settings); e != nil || !settings.NativeOnWaiting {
			t.Fatal(raw, settings, e)
		}
	}
	for _, raw := range []string{`{"expiry_threshold_days":4294967296,"native_enabled":true,"session_events":true}`, `{"expiry_threshold_days":1,"native_enabled":true,"native_enabled":false,"session_events":true}`, `{"expiry_threshold_days":1,"native_enabled":true,"session_events":true,"native_on_waiting":null}`} {
		if e := json.Unmarshal([]byte(raw), &settings); e == nil {
			t.Fatal("invalid settings accepted", raw)
		}
	}
}

func TestStoredSQLxIntegerAndIgnoredAnyBoundaries(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	n := mustCreate(t, r, input("integer", nil, nil))
	if e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE notifications SET read=x'37' WHERE id=?", n.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Get(ctx, n.ID); e == nil {
		t.Error("source SQLx i64 does not accept BLOB numeric coercion")
	}
	raw := `{"expiry_threshold_days":3,"native_enabled":true,"session_events":true,"future":` + strings.Repeat("[", 12000) + "0" + strings.Repeat("]", 12000) + "}"
	if e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO notification_settings(id,settings_json) VALUES(1,?)", raw)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	v, e := r.GetSettings(ctx)
	if e != nil || v != DefaultSettings() {
		t.Fatal("source ordinary Struct ignores deep unknown value", v, e)
	}
}
