package personalagentsrepo

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestSourceRoomAggregationCascadeAndAllReadIndexes(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a, b := newTestAgent(t, r), newTestAgent(t, r)
	rr := NewRooms(s)
	room, e := rr.Create(ctx, "ws", "standup", ptr("u1"))
	if e != nil {
		t.Fatal(e)
	}
	other, e := rr.Create(ctx, "ws", "other", nil)
	if e != nil {
		t.Fatal(e)
	}
	quiet, e := rr.Create(ctx, "ws", "quiet", nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct{ room, agent string }{{room.ID, a.ID}, {other.ID, b.ID}, {quiet.ID, a.ID}} {
		if e = rr.AddMember(ctx, v.room, v.agent); e != nil {
			t.Fatal(e)
		}
	}
	yes, e := rr.IsMember(ctx, room.ID, b.ID)
	if e != nil || yes {
		t.Fatal(yes, e)
	}
	members, e := rr.MembersByWorkspace(ctx, "ws")
	if e != nil || !reflect.DeepEqual(members[room.ID], []string{a.ID}) || !reflect.DeepEqual(members[other.ID], []string{b.ID}) {
		t.Fatal(members, e)
	}
	list, e := rr.ListForAgent(ctx, a.ID)
	if e != nil || len(list) != 2 {
		t.Fatal(list, e)
	}
	list, e = rr.ListForAgent(ctx, "nobody")
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	first, e := rr.AddMessage(ctx, NewRoomMessage{RoomID: room.ID, AuthorKind: "agent", AuthorID: a.ID, Text: "hello"})
	if e != nil {
		t.Fatal(e)
	}
	second, e := rr.AddMessage(ctx, NewRoomMessage{RoomID: room.ID, AuthorKind: "user", AuthorID: "u1", Text: "hi"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = rr.AddMessage(ctx, NewRoomMessage{RoomID: other.ID, AuthorKind: "user", Text: "elsewhere"})
	if e != nil {
		t.Fatal(e)
	}
	tail, e := rr.ListMessagesBefore(ctx, room.ID, nil, 1)
	if e != nil || len(tail) != 1 || tail[0].ID != second.ID || tail[0].CreatedAt != second.CreatedAt {
		t.Fatal(tail, e)
	}
	tail, e = rr.ListMessagesBefore(ctx, room.ID, &first.ID, 50)
	if e != nil || len(tail) != 0 {
		t.Fatal(tail, e)
	}
	activity, e := rr.ActivityByWorkspace(ctx, "ws")
	if e != nil || activity[room.ID].MessageCount != 2 || *activity[room.ID].LastMessageAt != second.CreatedAt || activity[other.ID].MessageCount != 1 {
		t.Fatal(activity, e)
	}
	if _, ok := activity[quiet.ID]; ok {
		t.Fatal(activity)
	}
	n, e := rr.RecountActivity(ctx)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if _, e = s.Writer.Exec(`DELETE FROM agent_room_messages WHERE id=?`, first.ID); e != nil {
		t.Fatal(e)
	}
	n, e = rr.RecountActivity(ctx)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	activity, e = rr.ActivityByWorkspace(ctx, "ws")
	if e != nil || activity[room.ID].MessageCount != 1 || *activity[room.ID].LastMessageAt != second.CreatedAt {
		t.Fatal(activity, e)
	}
	if e = r.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	yes, e = rr.IsMember(ctx, room.ID, a.ID)
	if e != nil || yes {
		t.Fatal(yes, e)
	}
	messages, e := rr.ListMessages(ctx, room.ID, nil, 50)
	if e != nil || len(messages) != 1 {
		t.Fatal("agent deletion lost visiblemessages", messages, e)
	}
	for _, v := range []struct {
		sql, contains string
		forbidden     string
	}{{`SELECT * FROM agent_room_messages WHERE room_id='r' AND rowid>5 ORDER BY rowid ASC LIMIT 100`, "idx_arm_room_seq", "TEMP B-TREE"}, {`SELECT * FROM agent_room_messages WHERE room_id='r' AND rowid<9223372036854775807 ORDER BY rowid DESC LIMIT 100`, "idx_arm_room_seq", "TEMP B-TREE"}, {`SELECT rowid AS seq FROM agent_room_messages WHERE id='x' AND room_id='r'`, "INDEX", "TEMP B-TREE"}, {`SELECT id,message_count,last_message_at FROM agent_rooms WHERE workspace_id='w' AND message_count>0`, "idx_agent_rooms_ws", "agent_room_messages"}} {
		rows, e := s.Reader.Query("EXPLAIN QUERY PLAN " + v.sql)
		if e != nil {
			t.Fatal(e)
		}
		plan := ""
		for rows.Next() {
			var a, b, c int
			var detail string
			if e = rows.Scan(&a, &b, &c, &detail); e != nil {
				t.Fatal(e)
			}
			plan += detail
		}
		rows.Close()
		if !strings.Contains(plan, v.contains) || strings.Contains(plan, v.forbidden) {
			t.Fatal(v.sql, plan)
		}
	}
}
func TestSourceRearmStrayResetAndActualDefaults(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	s, e := r.CreateSchedule(ctx, NewAgentSchedule{AgentID: a.ID, Schedule: []byte(`{"cadence":"once"}`), Enabled: true})
	if e != nil || s.ArmedAt == nil || *s.ArmedAt != s.CreatedAt {
		t.Fatal(s, e)
	}
	if e = r.SetScheduleRuntime(ctx, s.ID, ptr("fired"), ptr("next")); e != nil {
		t.Fatal(e)
	}
	if e = r.RearmAgentSchedules(ctx, a.ID, "agent-resumed"); e != nil {
		t.Fatal(e)
	}
	got, e := r.GetSchedule(ctx, s.ID)
	if e != nil || got.LastRunAt == nil || *got.LastRunAt != "fired" || *got.ArmedAt != "agent-resumed" {
		t.Fatal(got, e)
	}
	got, e = r.UpdateSchedule(ctx, s.ID, AgentSchedulePatch{Directive: ptr("newwords"), ResetOnce: true})
	if e != nil || got.LastRunAt == nil || *got.LastRunAt != "fired" || *got.ArmedAt != "agent-resumed" {
		t.Fatal(got, e)
	}
	if e = r.SetScheduleRuntime(ctx, s.ID, nil, nil); e != nil {
		t.Fatal(e)
	}
	got, e = r.GetSchedule(ctx, s.ID)
	if e != nil || got.LastRunAt == nil || *got.LastRunAt != "fired" || got.NextRunAt != nil {
		t.Fatal(got, e)
	}
	if e = r.RearmSchedule(ctx, s.ID, "retimed", true); e != nil {
		t.Fatal(e)
	}
	got, e = r.GetSchedule(ctx, s.ID)
	if e != nil || got.LastRunAt != nil {
		t.Fatal(got, e)
	}
}
func TestSourceAutonomyCacheCapAndMalformedTypedSetScan(t *testing.T) {
	var e error
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	if _, e = r.Autonomy(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 513; i++ {
		if _, e = r.Autonomy(ctx, fmt.Sprintf("cache-miss-%d", i)); e != nil {
			t.Fatal(e)
		}
	}
	autonomyCache.Lock()
	n := len(autonomyCache.values)
	autonomyCache.Unlock()
	if n > 512 {
		t.Fatal(n)
	}
	if _, e = s.Writer.Exec(`INSERT INTO personal_agent_autonomy(agent_id,config_json,updated_at)VALUES(?,?,'now')`, a.ID, `{"proactive":{"enabled":true,"runs_per_day":-1}}`); e != nil {
		t.Fatal(e)
	}
	pairs, e := r.ListProactive(ctx)
	if e != nil || len(pairs) != 1 || !reflect.DeepEqual(pairs[0].Autonomy, DefaultAgentAutonomy()) {
		t.Fatal("SQL enabled filter+typed fallback must retainrow", pairs, e)
	}
}

func TestSourceRunsFinishPruneKeepTwoAndReap(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	for i := 0; i < 5; i++ {
		run, e := r.CreateRun(ctx, NewAgentRun{AgentID: a.ID, WorkspaceID: a.WorkspaceID, Trigger: "manual"})
		if e != nil || run.Status != "running" {
			t.Fatal(run, e)
		}
		if e = r.FinishRun(ctx, run.ID, FinishAgentRun{Status: "ok", Summary: fmt.Sprintf("run %d", i), ReportPath: ptr(fmt.Sprintf("/x/%d.md", i)), ReportRel: ptr(fmt.Sprintf("%d.md", i)), ReportHash: ptr(fmt.Sprintf("h%d", i)), Delivered: true, Attempts: 1}); e != nil {
			t.Fatal(e)
		}
		if _, e = s.Writer.Exec(`UPDATE personal_agent_runs SET started_at=? WHERE id=?`, fmt.Sprintf("2026-10-08T00:00:0%dZ", i), run.ID); e != nil {
			t.Fatal(e)
		}
	}
	h, e := r.LastOKReportHash(ctx, a.ID, "other")
	if e != nil || h == nil || *h != "h4" {
		t.Fatal(h, e)
	}
	paths, e := r.PruneRuns(ctx, a.ID, 2)
	if e != nil || len(paths) != 3 {
		t.Fatal(paths, e)
	}
	runs, e := r.ListRuns(ctx, a.ID, 100)
	if e != nil || len(runs) != 2 || runs[0].ReportRel == nil || *runs[0].ReportRel != "4.md" {
		t.Fatal(runs, e)
	}
	run, e := r.CreateRun(ctx, NewAgentRun{AgentID: a.ID, WorkspaceID: a.WorkspaceID, Trigger: "schedule"})
	if e != nil {
		t.Fatal(e)
	}
	n, e := r.ReapRunning(ctx)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	run, e = r.GetRun(ctx, run.ID)
	if e != nil || run.Status != "error" || run.Error == nil || *run.Error != "interrupted by daemon restart" {
		t.Fatal(run, e)
	}
}
