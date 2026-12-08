package personalagentsrepo

import (
	"context"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestSourceAgentRoomsMembershipActivityAndInsertionCursor(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	rr := NewRooms(s)
	room, e := rr.Create(ctx, a.WorkspaceID, "Team", nil)
	if e != nil {
		t.Fatal(e)
	}
	second, e := rr.Create(ctx, a.WorkspaceID, "Other", nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = rr.AddMember(ctx, room.ID, a.ID); e != nil {
		t.Fatal(e)
	}
	if e = rr.AddMember(ctx, room.ID, a.ID); e != nil {
		t.Fatal(e)
	}
	members, e := rr.ListMembers(ctx, room.ID)
	if e != nil || len(members) != 1 || members[0] != a.ID {
		t.Fatal(members, e)
	}
	yes, e := rr.IsMember(ctx, room.ID, a.ID)
	if e != nil || !yes {
		t.Fatal(yes, e)
	}
	rooms, e := rr.ListForAgent(ctx, a.ID)
	if e != nil || len(rooms) != 1 || rooms[0].ID != room.ID {
		t.Fatal(rooms, e)
	}
	all, e := rr.ListByWorkspace(ctx, a.WorkspaceID)
	if e != nil || len(all) != 2 {
		t.Fatal(all, e)
	}
	by, e := rr.MembersByWorkspace(ctx, a.WorkspaceID)
	if e != nil || len(by) != 1 || len(by[room.ID]) != 1 {
		t.Fatal(by, e)
	}
	activity, e := rr.ActivityByWorkspace(ctx, a.WorkspaceID)
	if e != nil || len(activity) != 0 {
		t.Fatal(activity, e)
	}
	// Deliberately nonlexical ids and timestamps: source pages insertion rowid.
	for i, id := range []string{"z", "a", "m"} {
		if _, e = s.Writer.Exec(`INSERT INTO agent_room_messages(id,room_id,author_kind,author_id,text,created_at)VALUES(?,?,'agent',?,?,?)`, id, room.ID, a.ID, id, []string{"later", "earlier", "middle"}[i]); e != nil {
			t.Fatal(e)
		}
	}
	msg, e := rr.AddMessage(ctx, NewRoomMessage{RoomID: second.ID, AuthorKind: "user", AuthorID: "actor", Text: "hello"})
	if e != nil || msg.Text != "hello" {
		t.Fatal(msg, e)
	}
	activity, e = rr.ActivityByWorkspace(ctx, a.WorkspaceID)
	if e != nil || activity[second.ID].MessageCount != 1 || activity[second.ID].LastMessageAt == nil || *activity[second.ID].LastMessageAt != msg.CreatedAt {
		t.Fatal(activity, e)
	}
	forward, e := rr.ListMessages(ctx, room.ID, nil, 5000)
	if e != nil || len(forward) != 3 || forward[0].ID != "z" || forward[1].ID != "a" || forward[2].ID != "m" {
		t.Fatal(forward, e)
	}
	forward, e = rr.ListMessages(ctx, room.ID, ptr("a"), 0)
	if e != nil || len(forward) != 1 || forward[0].ID != "m" {
		t.Fatal(forward, e)
	}
	forward, e = rr.ListMessages(ctx, room.ID, &msg.ID, 2)
	if e != nil || len(forward) != 2 || forward[0].ID != "z" {
		t.Fatal("foreigncursor must startfrombeginning", forward, e)
	}
	back, e := rr.ListMessagesBefore(ctx, room.ID, nil, 2)
	if e != nil || len(back) != 2 || back[0].ID != "a" || back[1].ID != "m" {
		t.Fatal(back, e)
	}
	back, e = rr.ListMessagesBefore(ctx, room.ID, ptr("m"), 2)
	if e != nil || len(back) != 2 || back[0].ID != "z" || back[1].ID != "a" {
		t.Fatal(back, e)
	}
	back, e = rr.ListMessagesBefore(ctx, room.ID, &msg.ID, 2)
	if e != nil || len(back) != 0 {
		t.Fatal("foreignbefore must beempty", back, e)
	}
	count, e := rr.RecountActivity(ctx)
	if e != nil || count != 1 {
		t.Fatal(count, e)
	}
	activity, e = rr.ActivityByWorkspace(ctx, a.WorkspaceID)
	if e != nil || activity[room.ID].MessageCount != 3 || *activity[room.ID].LastMessageAt != "middle" { // MAX is lexicographic: later > middle? actually middle > later.
		t.Fatal(activity, e)
	}
	if _, e = s.Writer.Exec(`UPDATE agent_rooms SET last_message_at='wrong' WHERE id=?`, room.ID); e != nil {
		t.Fatal(e)
	}
	count, e = rr.RecountActivity(ctx)
	if e != nil || count != 0 {
		t.Fatal("source only repairs countdrift", count, e)
	}
	renamed, e := rr.Rename(ctx, room.ID, "Renamed")
	if e != nil || renamed.Name != "Renamed" {
		t.Fatal(renamed, e)
	}
	if e = rr.RemoveMember(ctx, room.ID, a.ID); e != nil {
		t.Fatal(e)
	}
	yes, e = rr.IsMember(ctx, room.ID, a.ID)
	if e != nil || yes {
		t.Fatal(yes, e)
	}
	if e = rr.Delete(ctx, room.ID); e != nil {
		t.Fatal(e)
	}
	_, e = rr.Get(ctx, room.ID)
	kind(t, e, core.NotFound)
	if e = rr.Delete(ctx, room.ID); e != nil {
		t.Fatal(e)
	}
	forward, e = rr.ListMessages(ctx, room.ID, nil, 10)
	if e != nil || len(forward) != 0 {
		t.Fatal("cascade", forward, e)
	}
	rows, e := s.Reader.Query(`EXPLAIN QUERY PLAN SELECT * FROM agent_room_messages WHERE room_id=? AND rowid<? ORDER BY rowid DESC LIMIT ?`, second.ID, 9223372036854775807, 10)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if e = rows.Scan(&id, &parent, &unused, &detail); e != nil {
			t.Fatal(e)
		}
		plan += detail
	}
	if !strings.Contains(plan, "idx_arm_room_seq") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatal(plan)
	}
}
func TestSourceRoomMessageAtomicFailureAndSourceLimits(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	rr := NewRooms(s)
	room, e := rr.Create(ctx, a.WorkspaceID, "Team", nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`CREATE TRIGGER reject_activity BEFORE UPDATE OF message_count ON agent_rooms BEGIN SELECT RAISE(ABORT,'fixture');END`); e != nil {
		t.Fatal(e)
	}
	_, e = rr.AddMessage(ctx, NewRoomMessage{RoomID: room.ID, AuthorKind: "user", Text: "rollback"})
	if e == nil {
		t.Fatal("must fail")
	}
	messages, e := rr.ListMessages(ctx, room.ID, nil, 10)
	if e != nil || len(messages) != 0 {
		t.Fatal("insert notrolledback", messages, e)
	}
	if _, e = s.Writer.Exec(`DROP TRIGGER reject_activity`); e != nil {
		t.Fatal(e)
	}
	if e = rr.AddMember(ctx, room.ID, "missing"); e == nil {
		t.Fatal("foreign key must fail")
	}
	for i := 0; i < 505; i++ {
		if _, e = s.Writer.Exec(`INSERT INTO agent_room_messages(id,room_id,author_kind,author_id,text,created_at)VALUES(?,?,'user','','','')`, core.NewID(), room.ID); e != nil {
			t.Fatal(e)
		}
	}
	messages, e = rr.ListMessages(ctx, room.ID, nil, 900)
	if e != nil || len(messages) != 500 {
		t.Fatal(len(messages), e)
	}
	messages, e = rr.ListMessagesBefore(ctx, room.ID, nil, -1)
	if e != nil || len(messages) != 1 {
		t.Fatal(len(messages), e)
	}
}
