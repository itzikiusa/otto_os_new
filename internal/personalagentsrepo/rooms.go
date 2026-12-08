package personalagentsrepo

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"otto/internal/core"
	"otto/internal/state"
	"slices"
)

type RoomsRepo struct{ store *state.Store }

func NewRooms(store *state.Store) *RoomsRepo { return &RoomsRepo{store: store} }
func (r *RoomsRepo) Store() *state.Store     { return r.store }

const roomColumns = `id,workspace_id,name,created_by,created_at,updated_at`
const messageColumns = `id,room_id,author_kind,author_id,text,created_at`

func scanRoom(row scanner) (AgentRoom, error) {
	var v AgentRoom
	e := row.Scan(txt(&v.ID), txt(&v.WorkspaceID), txt(&v.Name), opt(&v.CreatedBy), txt(&v.CreatedAt), txt(&v.UpdatedAt))
	return v, e
}
func scanMessage(row scanner) (AgentRoomMessage, error) {
	var v AgentRoomMessage
	e := row.Scan(txt(&v.ID), txt(&v.RoomID), txt(&v.AuthorKind), txt(&v.AuthorID), txt(&v.Text), txt(&v.CreatedAt))
	return v, e
}
func (r *RoomsRepo) Create(ctx context.Context, workspaceID, name string, createdBy *string) (AgentRoom, error) {
	id, now := core.NewID(), stamp()
	_, e := r.store.Writer.ExecContext(ctx, `INSERT INTO agent_rooms(id,workspace_id,name,created_by,created_at,updated_at)VALUES(?,?,?,?,?,?)`, id, workspaceID, name, createdBy, now, now)
	if e != nil {
		return AgentRoom{}, dbError("create agent room", e)
	}
	return r.Get(ctx, id)
}
func (r *RoomsRepo) Get(ctx context.Context, id string) (AgentRoom, error) {
	v, e := scanRoom(r.store.Reader.QueryRowContext(ctx, `SELECT `+roomColumns+` FROM agent_rooms WHERE id=?`, id))
	return v, dbError("agent room not found", e)
}
func (r *RoomsRepo) list(ctx context.Context, q, label, id string) ([]AgentRoom, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, id)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []AgentRoom{}
	for rows.Next() {
		v, e := scanRoom(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, v)
	}
	return out, dbError(label, rows.Err())
}
func (r *RoomsRepo) ListByWorkspace(ctx context.Context, id string) ([]AgentRoom, error) {
	return r.list(ctx, `SELECT `+roomColumns+` FROM agent_rooms WHERE workspace_id=? ORDER BY created_at ASC`, "list agent rooms", id)
}
func (r *RoomsRepo) ListForAgent(ctx context.Context, id string) ([]AgentRoom, error) {
	return r.list(ctx, `SELECT r.id,r.workspace_id,r.name,r.created_by,r.created_at,r.updated_at FROM agent_rooms r JOIN agent_room_members m ON m.room_id=r.id WHERE m.agent_id=? ORDER BY r.created_at ASC`, "list agent rooms for agent", id)
}
func (r *RoomsRepo) MembersByWorkspace(ctx context.Context, id string) (map[string][]string, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT m.room_id,m.agent_id FROM agent_room_members m JOIN agent_rooms r ON r.id=m.room_id WHERE r.workspace_id=? ORDER BY m.created_at ASC`, id)
	if e != nil {
		return nil, dbError("list agent room members by workspace", e)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var room, agent string
		if e = rows.Scan(txt(&room), txt(&agent)); e != nil {
			return nil, dbError("list agent room members by workspace", e)
		}
		out[room] = append(out[room], agent)
	}
	return out, dbError("list agent room members by workspace", rows.Err())
}
func (r *RoomsRepo) ActivityByWorkspace(ctx context.Context, id string) (map[string]RoomActivity, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT id,message_count,last_message_at FROM agent_rooms WHERE workspace_id=? AND message_count>0`, id)
	if e != nil {
		return nil, dbError("agent room activity", e)
	}
	defer rows.Close()
	out := map[string]RoomActivity{}
	for rows.Next() {
		var id string
		var a RoomActivity
		if e = rows.Scan(txt(&id), integer{&a.MessageCount}, opt(&a.LastMessageAt)); e != nil {
			return nil, dbError("agent room activity", e)
		}
		out[id] = a
	}
	return out, dbError("agent room activity", rows.Err())
}
func (r *RoomsRepo) RecountActivity(ctx context.Context) (uint64, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE agent_rooms SET message_count=(SELECT COUNT(*) FROM agent_room_messages m WHERE m.room_id=agent_rooms.id),last_message_at=(SELECT MAX(m.created_at) FROM agent_room_messages m WHERE m.room_id=agent_rooms.id) WHERE message_count!=(SELECT COUNT(*) FROM agent_room_messages m WHERE m.room_id=agent_rooms.id)`)
	if e != nil {
		return 0, dbError("recount agent room activity", e)
	}
	n, e := res.RowsAffected()
	return uint64(n), dbError("recount agent room activity", e)
}
func (r *RoomsRepo) Rename(ctx context.Context, id, name string) (AgentRoom, error) {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE agent_rooms SET name=?,updated_at=? WHERE id=?`, name, stamp(), id)
	if e != nil {
		return AgentRoom{}, dbError("rename agent room", e)
	}
	return r.Get(ctx, id)
}
func (r *RoomsRepo) Delete(ctx context.Context, id string) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM agent_rooms WHERE id=?`, id)
	return dbError("delete agent room", e)
}
func (r *RoomsRepo) AddMember(ctx context.Context, roomID, agentID string) error {
	_, e := r.store.Writer.ExecContext(ctx, `INSERT OR IGNORE INTO agent_room_members(room_id,agent_id,created_at)VALUES(?,?,?)`, roomID, agentID, stamp())
	return dbError("add agent room member", e)
}
func (r *RoomsRepo) RemoveMember(ctx context.Context, roomID, agentID string) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM agent_room_members WHERE room_id=? AND agent_id=?`, roomID, agentID)
	return dbError("remove agent room member", e)
}
func (r *RoomsRepo) ListMembers(ctx context.Context, id string) ([]string, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT agent_id FROM agent_room_members WHERE room_id=? ORDER BY created_at ASC`, id)
	if e != nil {
		return nil, dbError("list agent room members", e)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(txt(&id)); e != nil {
			return nil, dbError("list agent room members", e)
		}
		out = append(out, id)
	}
	return out, dbError("list agent room members", rows.Err())
}
func (r *RoomsRepo) IsMember(ctx context.Context, roomID, agentID string) (bool, error) {
	var one int
	e := r.store.Reader.QueryRowContext(ctx, `SELECT 1 FROM agent_room_members WHERE room_id=? AND agent_id=?`, roomID, agentID).Scan(&one)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	return e == nil, dbError("check agent room membership", e)
}
func (r *RoomsRepo) AddMessage(ctx context.Context, m NewRoomMessage) (AgentRoomMessage, error) {
	out := AgentRoomMessage{ID: core.NewID(), RoomID: m.RoomID, AuthorKind: m.AuthorKind, AuthorID: m.AuthorID, Text: m.Text, CreatedAt: stamp()}
	e := New(r.store).write(ctx, "add agent room message tx", "add agent room message commit", func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO agent_room_messages(id,room_id,author_kind,author_id,text,created_at)VALUES(?,?,?,?,?,?)`, out.ID, m.RoomID, m.AuthorKind, m.AuthorID, m.Text, out.CreatedAt)
		if e != nil {
			return dbError("add agent room message", e)
		}
		_, e = tx.ExecContext(ctx, `UPDATE agent_rooms SET message_count=message_count+1,last_message_at=? WHERE id=?`, out.CreatedAt, m.RoomID)
		return dbError("bump agent room activity", e)
	})
	if e != nil {
		return AgentRoomMessage{}, e
	}
	return out, nil
}
func (r *RoomsRepo) cursorSeq(ctx context.Context, roomID, id string) (*int64, error) {
	var seq int64
	e := r.store.Reader.QueryRowContext(ctx, `SELECT rowid AS seq FROM agent_room_messages WHERE id=? AND room_id=?`, id, roomID).Scan(integer{&seq})
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("agent room message cursor", e)
	}
	return &seq, nil
}
func (r *RoomsRepo) listMessages(ctx context.Context, roomID string, cursor *string, limit int64, before bool) ([]AgentRoomMessage, error) {
	bound := int64(0)
	op, order, label := ">", "ASC", "list agent room messages"
	if before {
		bound = math.MaxInt64
		op, order, label = "<", "DESC", "list agent room messages before"
	}
	if cursor != nil {
		seq, e := r.cursorSeq(ctx, roomID, *cursor)
		if e != nil {
			return nil, e
		}
		if seq != nil {
			bound = *seq
		} else if before {
			return []AgentRoomMessage{}, nil
		}
	}
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT `+messageColumns+` FROM agent_room_messages WHERE room_id=? AND rowid `+op+` ? ORDER BY rowid `+order+` LIMIT ?`, roomID, bound, min(max(limit, 1), 500))
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []AgentRoomMessage{}
	for rows.Next() {
		v, e := scanMessage(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, v)
	}
	if before {
		slices.Reverse(out)
	}
	return out, dbError(label, rows.Err())
}
func (r *RoomsRepo) ListMessages(ctx context.Context, id string, after *string, limit int64) ([]AgentRoomMessage, error) {
	return r.listMessages(ctx, id, after, limit, false)
}
func (r *RoomsRepo) ListMessagesBefore(ctx context.Context, id string, before *string, limit int64) ([]AgentRoomMessage, error) {
	return r.listMessages(ctx, id, before, limit, true)
}
