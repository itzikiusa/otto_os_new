package personalagentshttp

import (
	"context"
	"net/http"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/personalagentsrepo"
	"strings"
)

func (h *Handler) loadRoom(ctx context.Context, a auth.Context, id string, role auth.Role) (personalagentsrepo.AgentRoom, error) {
	v, e := h.o.Rooms.Get(ctx, id)
	if e != nil {
		return v, e
	}
	return v, h.o.Policy.roles.Check(ctx, a.EffectiveUser, v.WorkspaceID, role)
}
func (h *Handler) sessionAgent(ctx context.Context, a auth.Context, sid string) (personalagentsrepo.PersonalAgent, error) {
	s, e := h.o.Manager.Get(ctx, sid)
	if e != nil {
		return personalagentsrepo.PersonalAgent{}, invalid("unknown session_id")
	}
	if !a.EffectiveUser.IsRoot && s.CreatedBy != a.EffectiveUser.ID {
		return personalagentsrepo.PersonalAgent{}, forbidden("session belongs to another user")
	}
	m, _ := jsonValue(s.Meta).(map[string]any)
	id, _ := m["personal_agent"].(string)
	if id == "" {
		return personalagentsrepo.PersonalAgent{}, invalid("session is not a personal-agent session")
	}
	return h.o.Agents.Get(ctx, id)
}
func (h *Handler) roomRoute(w http.ResponseWriter, r *http.Request, a auth.Context, op string, p map[string]string) (any, error, bool) {
	ctx := r.Context()
	id := p["id"]
	repo := h.o.Rooms
	switch op {
	case "rooms":
		if e := h.o.Policy.roles.Check(ctx, a.EffectiveUser, id, auth.Viewer); e != nil {
			return nil, e, false
		}
		rows, e := repo.ListByWorkspace(ctx, id)
		if e != nil {
			return nil, e, false
		}
		members, e := repo.MembersByWorkspace(ctx, id)
		if e != nil {
			return nil, e, false
		}
		activity, e := repo.ActivityByWorkspace(ctx, id)
		if e != nil {
			return nil, e, false
		}
		out := []any{}
		for _, room := range rows {
			ids := members[room.ID]
			if ids == nil {
				ids = []string{}
			}
			act := activity[room.ID]
			out = append(out, object("members", ids, "message_count", act.MessageCount, "last_message_at", act.LastMessageAt, "room", room))
		}
		return out, nil, false
	case "create-room":
		m, ok := decode(w, r, roomSchema)
		if !ok {
			return nil, nil, true
		}
		if e := h.o.Policy.roles.Check(ctx, a.EffectiveUser, id, auth.Editor); e != nil {
			return nil, e, false
		}
		name, e := roomName(stringValue(m, "name", ""))
		if e != nil {
			return nil, e, false
		}
		v, e := repo.Create(ctx, id, name, &a.EffectiveUser.ID)
		return v, e, false
	case "room":
		room, e := h.loadRoom(ctx, a, id, auth.Viewer)
		if e != nil {
			return nil, e, false
		}
		members, e := repo.ListMembers(ctx, id)
		if e != nil {
			return nil, e, false
		}
		return object("room", room, "members", members), nil, false
	case "update-room":
		m, ok := decode(w, r, roomSchema)
		if !ok {
			return nil, nil, true
		}
		if _, e := h.loadRoom(ctx, a, id, auth.Editor); e != nil {
			return nil, e, false
		}
		name, e := roomName(stringValue(m, "name", ""))
		if e != nil {
			return nil, e, false
		}
		v, e := repo.Rename(ctx, id, name)
		return v, e, false
	case "delete-room":
		if _, e := h.loadRoom(ctx, a, id, auth.Editor); e != nil {
			return nil, e, false
		}
		if e := repo.Delete(ctx, id); e != nil {
			return nil, e, false
		}
		return okObject(), nil, false
	case "add-member":
		m, ok := decode(w, r, memberSchema)
		if !ok {
			return nil, nil, true
		}
		room, e := h.loadRoom(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		agent, e := h.o.Agents.Get(ctx, stringValue(m, "agent_id", ""))
		if e != nil {
			return nil, e, false
		}
		if agent.WorkspaceID != room.WorkspaceID {
			return nil, invalid("agent belongs to a different workspace"), false
		}
		if e = repo.AddMember(ctx, id, agent.ID); e != nil {
			return nil, e, false
		}
		return okObject(), nil, false
	case "remove-member":
		if _, e := h.loadRoom(ctx, a, id, auth.Editor); e != nil {
			return nil, e, false
		}
		if e := repo.RemoveMember(ctx, id, p["agent_id"]); e != nil {
			return nil, e, false
		}
		return okObject(), nil, false
	case "messages":
		q, ok := parseQuery(w, r, map[string]string{"after": "string", "before": "string", "tail": "bool", "limit": "i64", "session_id": "string"})
		if !ok {
			return nil, nil, true
		}
		sid, e := boundRoomSession(a, q.str("session_id"))
		if e != nil {
			return nil, e, false
		}
		if _, e = h.loadRoom(ctx, a, id, auth.Viewer); e != nil {
			return nil, e, false
		}
		if sid != nil && *sid != "" {
			agent, e := h.sessionAgent(ctx, a, *sid)
			if e != nil {
				return nil, e, false
			}
			member, e := repo.IsMember(ctx, id, agent.ID)
			if e != nil {
				return nil, e, false
			}
			if !member {
				return nil, forbidden("agent is not a member of this room"), false
			}
		}
		limit := int64(100)
		if v, ok := q.limits["limit"]; ok {
			limit = v
		}
		after, before := q.str("after"), q.str("before")
		if after == nil && (before != nil || q.bools["tail"]) {
			v, e := repo.ListMessagesBefore(ctx, id, before, limit)
			return v, e, false
		}
		v, e := repo.ListMessages(ctx, id, after, limit)
		return v, e, false
	case "post-message":
		m, ok := decode(w, r, postMessageSchema)
		if !ok {
			return nil, nil, true
		}
		sid, e := boundRoomSession(a, httpString(m, "session_id"))
		if e != nil {
			return nil, e, false
		}
		room, e := h.loadRoom(ctx, a, id, auth.Editor)
		if e != nil {
			return nil, e, false
		}
		text := strings.TrimSpace(stringValue(m, "text", ""))
		if text == "" {
			return nil, invalid("text is required"), false
		}
		if len(text) > MaxRoomPostBytes {
			return nil, invalid("message exceeds the 16384-byte room post cap"), false
		}
		kind, author := "user", a.EffectiveUser.ID
		if sid != nil && *sid != "" {
			agent, e := h.sessionAgent(ctx, a, *sid)
			if e != nil {
				return nil, e, false
			}
			if agent.WorkspaceID != room.WorkspaceID {
				return nil, forbidden("agent belongs to a different workspace"), false
			}
			member, e := repo.IsMember(ctx, id, agent.ID)
			if e != nil {
				return nil, e, false
			}
			if !member {
				return nil, forbidden("agent is not a member of this room"), false
			}
			kind, author = "agent", agent.ID
		}
		msg, e := repo.AddMessage(ctx, personalagentsrepo.NewRoomMessage{RoomID: id, AuthorKind: kind, AuthorID: author, Text: text})
		if e != nil {
			return nil, e, false
		}
		_, _ = h.o.Events.Publish(events.AgentRoomMessage{WorkspaceID: room.WorkspaceID, RoomID: msg.RoomID, MessageID: msg.ID, AuthorKind: msg.AuthorKind, AuthorID: msg.AuthorID, Text: msg.Text, CreatedAt: msg.CreatedAt})
		return msg, nil, false
	}
	panic("unmatched personal agent room operation")
}
