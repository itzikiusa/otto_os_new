package retention

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

var fixtureNow = time.Date(2026, 10, 24, 12, 0, 0, 123000000, time.UTC)

func ago(days int) string {
	v, _ := chronotime.FromTime(fixtureNow.AddDate(0, 0, -days))
	return v.RFC3339()
}
func fixture(t *testing.T) (*state.Store, *Repo) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "owned.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.Writer.SetMaxOpenConns(1)
	exec(t, s, "PRAGMA foreign_keys=OFF")
	r := New(s)
	r.now = func() chronotime.Time { v, _ := chronotime.FromTime(fixtureNow); return v }
	return s, r
}
func exec(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if _, e := s.Writer.ExecContext(context.Background(), q, args...); e != nil {
		t.Fatal(q, e)
	}
}
func count(t *testing.T, s *state.Store, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if e := s.Reader.QueryRowContext(context.Background(), q, args...).Scan(&n); e != nil {
		t.Fatal(q, e)
	}
	return n
}
func ids(t *testing.T, s *state.Store, q string) []string {
	t.Helper()
	rows, e := s.Reader.QueryContext(context.Background(), q)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if e = rows.Scan(&v); e != nil {
			t.Fatal(e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	sort.Strings(out)
	return out
}
func same(t *testing.T, a, b any) {
	t.Helper()
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("got %#v want %#v", a, b)
	}
}
func prune(t *testing.T, r *Repo, p Policy) Report {
	t.Helper()
	v, e := r.Prune(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func event(t *testing.T, s *state.Store, id, item, stamp string) {
	t.Helper()
	exec(t, s, `INSERT INTO work_events(id,work_item_id,workspace_id,ts,actor,event_type,payload_json,created_at) VALUES(?,?,'w',?,'system','progress','{}',?)`, id, item, stamp, stamp)
}
func TestSourcePolicyDefaultsMergeAndFloors(t *testing.T) {
	same(t, FromSetting(nil), DefaultPolicy())
	p := FromSetting(json.RawMessage(`{"mcp_audit_days":1,"audit_log_days":2,"work_events_keep_per_item":3}`))
	same(t, p.MCPAuditDays, int64(MinDays))
	same(t, p.AuditLogDays, int64(MinAuditLogDays))
	same(t, p.WorkEventsKeepPerItem, int64(MinKeepPerItem))
	same(t, p.WorkEventsDays, int64(30))
	same(t, p.WorkEventsIdleDays, int64(DefaultWorkEventsIdleDays))
	same(t, FromSetting(json.RawMessage(`{"work_events_days":60,"work_events_idle_days":10}`)).WorkEventsIdleDays, int64(60))
	same(t, FromSetting(json.RawMessage(`"nope"`)), DefaultPolicy())
}
func TestSourceWorkEventsKeepNewestPerItemAndYoungRows(t *testing.T) {
	s, r := fixture(t)
	for i := 0; i < 60; i++ {
		event(t, s, fmt.Sprintf("a-old-%03d", i), "A", ago(100+i))
	}
	for i := 0; i < 5; i++ {
		event(t, s, fmt.Sprint("a-new-", i), "A", ago(1))
	}
	for i := 0; i < 70; i++ {
		event(t, s, fmt.Sprint("b-", i), "B", ago(2))
	}
	for i := 0; i < 10; i++ {
		event(t, s, fmt.Sprint("c-", i), "C", ago(400))
		event(t, s, fmt.Sprint("d-", i), "D", ago(40+i))
	}
	p := DefaultPolicy()
	p.WorkEventsKeepPerItem = 50
	v := prune(t, r, p)
	same(t, v.WorkEvents, uint64(25))
	same(t, count(t, s, "SELECT COUNT(*) FROM work_events WHERE work_item_id='A'"), int64(50))
	same(t, count(t, s, "SELECT COUNT(*) FROM work_events WHERE id LIKE 'a-new-%'"), int64(5))
	same(t, count(t, s, "SELECT COUNT(*) FROM work_events WHERE work_item_id='B'"), int64(70))
	same(t, count(t, s, "SELECT COUNT(*) FROM work_events WHERE work_item_id='C'"), int64(0))
	same(t, count(t, s, "SELECT COUNT(*) FROM work_events WHERE work_item_id='D'"), int64(10))
	same(t, prune(t, r, p).Total(), uint64(0))
}
func TestSourceAgeWindowsAndDisableSwitch(t *testing.T) {
	s, r := fixture(t)
	for _, v := range []struct {
		id   string
		days int
	}{{"old", 120}, {"young", 10}} {
		exec(t, s, "INSERT INTO mcp_tool_calls(id,tool,args_json,ok,created_at) VALUES(?,'t','{}',1,?)", v.id, ago(v.days))
		exec(t, s, "INSERT INTO mcp_call_log(id,tool,decision,created_at) VALUES(?,'t','allowed',?)", v.id, ago(v.days))
		exec(t, s, "INSERT INTO audit_log(id,ts,action) VALUES(?,?,'x')", v.id, ago(v.days))
	}
	off := DefaultPolicy()
	off.Enabled = false
	same(t, prune(t, r, off).Total(), uint64(0))
	v := prune(t, r, DefaultPolicy())
	same(t, []uint64{v.MCPToolCalls, v.MCPCallLog, v.AuditLog}, []uint64{1, 1, 1})
	for _, table := range []string{"mcp_tool_calls", "mcp_call_log", "audit_log"} {
		same(t, ids(t, s, "SELECT id FROM "+table), []string{"young"})
	}
}
func TestSourceReviewArtifactsOnlyFinishedOld(t *testing.T) {
	s, r := fixture(t)
	for _, v := range []struct{ id, status string }{{"done", "done"}, {"run", "running"}, {"err", "error"}} {
		exec(t, s, `INSERT INTO pr_reviews(id,repo_id,pr_number,status,created_at) VALUES(?,'r',1,?,?)`, v.id, v.status, ago(30))
	}
	for _, v := range []struct {
		id   string
		days int
	}{{"done", 20}, {"run", 20}, {"err", 2}, {"gone", 20}} {
		exec(t, s, `INSERT INTO review_agent_prompts(review_id,agent_index,prompt,created_at) VALUES(?,0,'p',?)`, v.id, ago(v.days))
		exec(t, s, `INSERT INTO review_diffs(review_id,diff,created_at) VALUES(?,'d',?)`, v.id, ago(v.days))
	}
	v := prune(t, r, DefaultPolicy())
	same(t, []uint64{v.ReviewAgentPrompts, v.ReviewDiffs}, []uint64{2, 2})
	for _, table := range []string{"review_agent_prompts", "review_diffs"} {
		same(t, ids(t, s, "SELECT review_id FROM "+table), []string{"err", "run"})
	}
	same(t, FromSetting(json.RawMessage(`{"review_retry_days":1}`)).ReviewRetryDays, int64(MinReviewRetryDays))
}
func TestSourceDedupeMigrationKeepsEarliestArtifactAdded(t *testing.T) {
	s, _ := fixture(t)
	for _, v := range []struct{ id, stamp, payload, actor string }{{"d1", "2026-01-01", `{"ref":"x"}`, "agent"}, {"d2", "2026-01-02", `{"ref":"x"}`, "agent"}, {"d3", "2026-01-03", `{"ref":"x"}`, "agent"}, {"d4", "2026-01-02", `{"ref":"y"}`, "agent"}, {"d5", "2026-01-04", `{"ref":"x"}`, "user"}} {
		exec(t, s, `INSERT INTO work_events(id,work_item_id,workspace_id,ts,actor,event_type,payload_json,created_at) VALUES(?,'I','w',?,?,'artifact_added',?,?)`, v.id, v.stamp+"T00:00:00+00:00", v.actor, v.payload, v.stamp+"T00:00:00+00:00")
	}
	raw, e := os.ReadFile("../state/migrations/0142_work_events_dedupe_retention.sql")
	if e != nil {
		t.Fatal(e)
	}
	var deletion string
	for _, part := range strings.Split(string(raw), ";") {
		if strings.Contains(part, "DELETE FROM work_events") {
			deletion = part
			break
		}
	}
	for i := 0; i < 2; i++ {
		exec(t, s, deletion)
	}
	same(t, ids(t, s, "SELECT id FROM work_events"), []string{"d1", "d4", "d5"})
}
func TestSourceNotificationsAgeWindowsAndRowCap(t *testing.T) {
	s, r := fixture(t)
	for _, v := range []struct {
		id         string
		days, read int
	}{{"read-old", 40, 1}, {"read-young", 5, 1}, {"unread-mid", 40, 0}, {"unread-ancient", 120, 0}} {
		exec(t, s, `INSERT INTO notifications(id,created_at,read,kind,severity,title,body) VALUES(?,?,?,'system','info','t','b')`, v.id, ago(v.days), v.read)
	}
	same(t, prune(t, r, DefaultPolicy()).Notifications, uint64(2))
	same(t, ids(t, s, "SELECT id FROM notifications"), []string{"read-young", "unread-mid"})
	for i := 1; i <= 1200; i++ {
		exec(t, s, `INSERT INTO notifications(id,created_at,read,kind,severity,title,body) VALUES(?,?,0,'system','info','t','b')`, fmt.Sprintf("cap-%05d", i), fixtureNow.Add(-time.Duration(1200-i)*time.Second).Format(time.RFC3339Nano))
	}
	p := DefaultPolicy()
	p.NotificationsMaxRows = 1
	prune(t, r, p)
	same(t, count(t, s, "SELECT COUNT(*) FROM notifications"), int64(500))
	same(t, count(t, s, "SELECT COUNT(*) FROM notifications WHERE id>='cap-00701'"), int64(500))
}
func TestSourceRoomMessagesCappedPerRoom(t *testing.T) {
	s, r := fixture(t)
	for _, room := range []struct {
		id string
		n  int
	}{{"big", 1300}, {"small", 20}} {
		exec(t, s, `INSERT INTO agent_rooms(id,workspace_id,name,created_at,updated_at) VALUES(?,'w',?,'x','x')`, room.id, room.id)
		for i := 1; i <= room.n; i++ {
			exec(t, s, `INSERT INTO agent_room_messages(id,room_id,author_kind,author_id,text,created_at) VALUES(?,?,'user','u','hi','x')`, fmt.Sprintf("%s-%05d", room.id, i), room.id)
		}
	}
	exec(t, s, `UPDATE agent_rooms SET message_count=(SELECT COUNT(*) FROM agent_room_messages m WHERE m.room_id=agent_rooms.id)`)
	same(t, prune(t, r, DefaultPolicy()).RoomMessages, uint64(0))
	same(t, count(t, s, "SELECT COUNT(*) FROM agent_room_messages"), int64(1320))
	p := DefaultPolicy()
	p.RoomMessagesKeepPerRoom = 1
	var statements []string
	r.observe = func(q string) { statements = append(statements, q) }
	same(t, prune(t, r, p).RoomMessages, uint64(800))
	for _, statement := range statements {
		if strings.Contains(statement, "GROUP BY room_id") {
			t.Fatal(statements)
		}
	}
	same(t, count(t, s, "SELECT COUNT(*) FROM agent_room_messages WHERE room_id='big' AND id>='big-00801'"), int64(500))
	same(t, count(t, s, "SELECT COUNT(*) FROM agent_room_messages WHERE room_id='small'"), int64(20))
	same(t, count(t, s, "SELECT message_count FROM agent_rooms WHERE id='big'"), int64(500))
}
func ottoRun(t *testing.T, s *state.Store, id, status, stamp string, pack any) {
	t.Helper()
	exec(t, s, `INSERT INTO otto_runs(id,workspace_id,title,source_kind,source_ref,status,proof_pack_id,created_by,created_at,updated_at) VALUES(?,'w','t','manual','r',? ,?,'u',?,?)`, id, status, pack, stamp, stamp)
	exec(t, s, `INSERT INTO otto_run_events(id,run_id,workspace_id,kind,message,created_at) VALUES(?,?,'w','note','m',?)`, "ev-"+id, id, stamp)
}
func opted() Policy { p := DefaultPolicy(); p.RunHistoryDays = 90; return p }
func TestSourceOttoRunsOnlyTerminalOldAndUnproven(t *testing.T) {
	s, r := fixture(t)
	ottoRun(t, s, "old-done", "completed", ago(200), nil)
	ottoRun(t, s, "old-failed", "failed", ago(120), nil)
	ottoRun(t, s, "old-live", "implementing", ago(200), nil)
	ottoRun(t, s, "old-proven", "completed", ago(200), "pp1")
	ottoRun(t, s, "young-done", "completed", ago(5), nil)
	v := prune(t, r, opted())
	same(t, v.RunHistory.OttoRuns, uint64(2))
	same(t, v.RunHistory.OttoRunEvents, uint64(2))
	same(t, ids(t, s, "SELECT id FROM otto_runs"), []string{"old-live", "old-proven", "young-done"})
	same(t, ids(t, s, "SELECT run_id FROM otto_run_events"), []string{"old-live", "old-proven", "young-done"})
}
func swarm(t *testing.T, s *state.Store) {
	t.Helper()
	exec(t, s, `INSERT INTO swarms(id,workspace_id,name,created_by,created_at,updated_at) VALUES('s1','w','S','u',?,?)`, ago(500), ago(500))
}
func TestSourceSwarmRunsRollIntoSpendBeforePruning(t *testing.T) {
	s, r := fixture(t)
	swarm(t, s)
	for _, v := range []struct {
		id, status   string
		finish, cost any
	}{{"old1", "done", ago(200), 1.5}, {"old2", "error", ago(150), nil}, {"old-running", "running", nil, 9.0}, {"young", "done", ago(3), 0.25}} {
		exec(t, s, `INSERT INTO swarm_runs(id,swarm_id,workspace_id,agent_id,status,cost_usd,enqueued_at,finished_at) VALUES(?,'s1','w','a',?,?,?,?)`, v.id, v.status, v.cost, ago(300), v.finish)
	}
	before, e := swarmrepo.New(s).SwarmSpend(context.Background(), "s1")
	if e != nil {
		t.Fatal(e)
	}
	same(t, before.TotalRuns, int64(4))
	same(t, prune(t, r, opted()).RunHistory.SwarmRuns, uint64(2))
	same(t, ids(t, s, "SELECT id FROM swarm_runs"), []string{"old-running", "young"})
	after, e := swarmrepo.New(s).SwarmSpend(context.Background(), "s1")
	if e != nil {
		t.Fatal(e)
	}
	same(t, after.TotalRuns, before.TotalRuns)
	if math.Abs(after.CostUSD-before.CostUSD) >= 1e-9 {
		t.Fatal(after, before)
	}
}
func TestSourceMessagesAgeOutFinishedLoopsKeepLastIteration(t *testing.T) {
	s, r := fixture(t)
	for _, v := range []struct {
		id   string
		days int
	}{{"m-old", 200}, {"m-young", 2}} {
		exec(t, s, `INSERT INTO swarm_messages(id,swarm_id,workspace_id,body,created_at) VALUES(?,'s','w','b',?)`, v.id, ago(v.days))
	}
	for _, v := range []struct {
		id, status string
		fin        any
	}{{"done-old", "succeeded", ago(200)}, {"done-young", "failed", ago(2)}, {"live", "running", nil}} {
		exec(t, s, `INSERT INTO goal_loops(id,workspace_id,name,repo_path,definition_json,limits_json,config_json,status,created_by,created_at,updated_at,finished_at) VALUES(?,'w','n','/r','{}','{}','{}',?,'u',?,?,?)`, v.id, v.status, ago(300), ago(300), v.fin)
		for idx := 1; idx <= 3; idx++ {
			exec(t, s, `INSERT INTO goal_loop_iterations(id,loop_id,workspace_id,idx,status,started_at) VALUES(?,?,'w',?,'done',?)`, fmt.Sprint(v.id, "-", idx), v.id, idx, ago(300))
		}
	}
	v := prune(t, r, opted())
	same(t, v.RunHistory.SwarmMessages, uint64(1))
	same(t, v.RunHistory.GoalLoopIterations, uint64(2))
	same(t, ids(t, s, "SELECT id FROM swarm_messages"), []string{"m-young"})
	same(t, ids(t, s, "SELECT id FROM goal_loop_iterations"), []string{"done-old-3", "done-young-1", "done-young-2", "done-young-3", "live-1", "live-2", "live-3"})
	same(t, prune(t, r, opted()).RunHistory.Total(), uint64(0))
}
func TestSourceRunHistoryOptInFloor(t *testing.T) {
	same(t, FromSetting(json.RawMessage(`{"run_history_days":1}`)).RunHistoryDays, int64(MinRunHistoryDays))
	same(t, DefaultPolicy().RunHistoryDays, int64(0))
	same(t, DefaultRunHistoryDays, int64(0))
	for _, v := range []int{0, -5} {
		same(t, FromSetting(json.RawMessage(fmt.Sprintf(`{"run_history_days":%d}`, v))).RunHistoryDays, int64(0))
	}
}
func TestSourceDefaultKeepsRunHistory(t *testing.T) {
	s, r := fixture(t)
	ottoRun(t, s, "old-done", "completed", ago(400), nil)
	same(t, prune(t, r, DefaultPolicy()).RunHistory.Total(), uint64(0))
	same(t, count(t, s, "SELECT COUNT(*) FROM otto_runs"), int64(1))
}
func TestReviewOverflowValidatedBeforeAnyDelete(t *testing.T) {
	s, r := fixture(t)
	event(t, s, "ancient", "idle", ago(400))
	p := DefaultPolicy()
	p.RunHistoryDays = math.MaxInt64
	_, e := r.Prune(context.Background(), p)
	if e == nil {
		t.Fatal("invalid run cutoff accepted")
	}
	var ce core.Error
	if !strings.Contains(e.Error(), "retention window of 9223372036854775807 days exceeds the supported date range") {
		t.Fatal(ce, e)
	}
	same(t, count(t, s, "SELECT COUNT(*) FROM work_events"), int64(1))
}
func TestReviewSettingValueStrictTypesDuplicateCollapseAndDisabled(t *testing.T) {
	for _, raw := range []string{`null`, `{"enabled":null}`, `{"audit_log_days":1.0}`, `{"audit_log_days":9223372036854775808}`, `{"unknown":1e400}`, `{"unknown":"\ud800"}`} {
		same(t, FromSetting(json.RawMessage(raw)), DefaultPolicy())
	}
	same(t, FromSetting(json.RawMessage(`{"enabled":false,"enabled":true}`)), DefaultPolicy())
	same(t, FromSetting(json.RawMessage(`{"Enabled":false}`)), DefaultPolicy())
	s, r := fixture(t)
	s.Close()
	p := DefaultPolicy()
	p.Enabled = false
	p.RunHistoryDays = math.MaxInt64
	same(t, prune(t, r, p), Report{})
}

func TestReviewSwarmRollbackAndExactUnstartedPredicate(t *testing.T) {
	s, r := fixture(t)
	p := DefaultPolicy()
	p.RunHistoryDays = 14
	swarm(t, s)
	for _, v := range []struct {
		id           string
		session, err any
	}{{"unstarted", nil, "stopped before the turn started"}, {"null", nil, nil}, {"other", nil, "boom"}, {"started", "session", "stopped before the turn started"}} {
		exec(t, s, `INSERT INTO swarm_runs(id,swarm_id,workspace_id,agent_id,status,kind,trigger,session_id,error,cost_usd,enqueued_at,finished_at) VALUES(?,'s1','w','a','stopped','scheduled','scheduled',?,?,2.0,?,?)`, v.id, v.session, v.err, ago(50), ago(40))
	}
	exec(t, s, `CREATE TRIGGER refuse_prune BEFORE DELETE ON swarm_runs BEGIN SELECT RAISE(ABORT,'private rollback barrier'); END`)
	if _, e := r.Prune(context.Background(), p); e == nil {
		t.Fatal("failed deletion committed rollup")
	}
	same(t, count(t, s, "SELECT pruned_runs FROM swarms WHERE id='s1'"), int64(0))
	same(t, count(t, s, "SELECT COUNT(*) FROM swarm_runs"), int64(4))
	exec(t, s, "DROP TRIGGER refuse_prune")
	same(t, prune(t, r, p).RunHistory.SwarmRuns, uint64(4))
	same(t, count(t, s, "SELECT pruned_runs FROM swarms WHERE id='s1'"), int64(3))
	var cost float64
	if e := s.Reader.QueryRow("SELECT pruned_cost_usd FROM swarms WHERE id='s1'").Scan(&cost); e != nil {
		t.Fatal(e)
	}
	same(t, cost, 6.0)
}
func TestReviewProofReferenceAndExplicitEventCascade(t *testing.T) {
	s, r := fixture(t)
	ottoRun(t, s, "indirect", "completed", ago(400), nil)
	exec(t, s, `INSERT INTO proof_packs(id,workspace_id,work_item_kind,work_item_id,created_by,created_at,updated_at) VALUES('proof','w','otto_run','indirect','u',?,?)`, ago(300), ago(300))
	same(t, prune(t, r, opted()).RunHistory.OttoRuns, uint64(0))
	same(t, count(t, s, "SELECT COUNT(*) FROM otto_run_events"), int64(1))
	exec(t, s, "DELETE FROM proof_packs")
	exec(t, s, "PRAGMA foreign_keys=ON")
	v := prune(t, r, opted())
	same(t, v.RunHistory.OttoRuns, uint64(1))
	same(t, v.RunHistory.OttoRunEvents, uint64(0))
	same(t, count(t, s, "SELECT COUNT(*) FROM otto_run_events"), int64(0))
}
func TestReviewBatchesCommitBeforeCancellableYieldAndKeepBoundaryTies(t *testing.T) {
	s, r := fixture(t)
	exec(t, s, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<2500) INSERT INTO audit_log(id,ts,action) SELECT 'audit-'||i,?,'test' FROM n`, ago(200))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempts := 0
	r.observe = func(q string) {
		if strings.HasPrefix(q, "DELETE FROM audit_log") {
			attempts++
			if attempts == 2 {
				cancel()
			}
		}
	}
	if _, e := r.Prune(ctx, DefaultPolicy()); e == nil {
		t.Fatal("cancelled batch continued")
	}
	same(t, count(t, s, "SELECT COUNT(*) FROM audit_log"), int64(1500))
	same(t, attempts, 2)
	same(t, batch, 1000)
	same(t, batchPause, 25*time.Millisecond)
	r.observe = nil
	for i := 0; i < 70; i++ {
		event(t, s, fmt.Sprint("tie-", i), "tied", ago(100))
	}
	event(t, s, "tie-recent", "tied", ago(1))
	p := DefaultPolicy()
	p.WorkEventsKeepPerItem = 50
	v := prune(t, r, p)
	same(t, v.WorkEvents, uint64(0))
	same(t, count(t, s, "SELECT COUNT(*) FROM work_events"), int64(71))
}
func TestReviewRunTransactionBeginErrorKeepsSourceContext(t *testing.T) {
	for _, kind := range []string{"swarm_runs", "otto_runs"} {
		t.Run(kind, func(t *testing.T) {
			s, r := fixture(t)
			if kind == "swarm_runs" {
				swarm(t, s)
				exec(t, s, `INSERT INTO swarm_runs(id,swarm_id,workspace_id,agent_id,status,enqueued_at,finished_at) VALUES('run','s1','w','a','done',?,?)`, ago(300), ago(200))
			} else {
				ottoRun(t, s, "run", "completed", ago(200), nil)
			}
			if e := s.Writer.Close(); e != nil {
				t.Fatal(e)
			}
			var e error
			if kind == "swarm_runs" {
				_, e = r.pruneSwarmRuns(context.Background(), ago(90))
			} else {
				_, _, e = r.pruneOttoRuns(context.Background(), ago(90))
			}
			if e == nil || !strings.Contains(e.Error(), "retention: "+kind+" begin:") {
				t.Fatal(e)
			}
		})
	}
}
