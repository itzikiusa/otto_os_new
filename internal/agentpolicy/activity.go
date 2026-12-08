package agentpolicy

import (
	"otto/internal/chronotime"
	"otto/internal/events"
	"sync"
	"sync/atomic"
)

const activityCapacity = 200

type ActivityItem struct {
	Seq        uint64  `json:"seq"`
	At         string  `json:"at"`
	Kind       string  `json:"kind"`
	Tool       string  `json:"tool"`
	Detail     string  `json:"detail"`
	SessionID  *string `json:"session_id"`
	ApprovalID *string `json:"approval_id"`
}
type activityRing struct {
	items      [activityCapacity]ActivityItem
	head, size int
}
type Activity struct {
	bus      *events.Bus
	bootID   string
	sequence atomic.Uint64
	mu       sync.Mutex
	rings    map[string]*activityRing
}

func newActivity(bus *events.Bus, bootID string) *Activity {
	out := &Activity{bus: bus, bootID: bootID, rings: map[string]*activityRing{}}
	out.sequence.Store(1)
	return out
}
func (a *Activity) LastSeq() uint64 {
	value := a.sequence.Load()
	if value == 0 {
		return 0
	}
	return value - 1
}
func (a *Activity) CursorIsCurrent(after uint64, epoch *string) bool {
	return (epoch == nil || *epoch == a.bootID) && after <= a.LastSeq()
}
func (a *Activity) push(agent string, item ActivityItem) {
	a.mu.Lock()
	ring := a.rings[agent]
	if ring == nil {
		ring = &activityRing{}
		a.rings[agent] = ring
	}
	if ring.size < activityCapacity {
		ring.items[(ring.head+ring.size)%activityCapacity] = item
		ring.size++
	} else {
		ring.items[ring.head] = item
		ring.head = (ring.head + 1) % activityCapacity
	}
	a.mu.Unlock()
}
func (a *Activity) announce(workspace, agent, kind string) {
	_, _ = a.bus.Publish(events.PersonalAgentActivity{WorkspaceID: workspace, AgentID: agent, Kind: kind})
}
func (a *Activity) RecordToolCall(workspace, agent, session, bare string, gate Gate) {
	kind, detail := "tool_call", "called otto."+bare
	switch gate.Kind {
	case Deny:
		kind, detail = "blocked", gate.Reason
	case ForceApproval:
		kind, detail = "approval_required", gate.Reason
	}
	sid := session
	item := ActivityItem{Seq: a.sequence.Add(1) - 1, At: chronotime.Now().RFC3339(), Kind: kind, Tool: bare, Detail: detail, SessionID: &sid}
	a.push(agent, item)
	a.announce(workspace, agent, kind)
}
func (a *Activity) RecordApprovalWaiting(workspace, agent string, session *string, bare, approval string) {
	id := approval
	item := ActivityItem{Seq: a.sequence.Add(1) - 1, At: chronotime.Now().RFC3339(), Kind: "approval_waiting", Tool: bare, Detail: "waiting for your approval to run otto." + bare, SessionID: cloneString(session), ApprovalID: &id}
	a.push(agent, item)
	a.announce(workspace, agent, item.Kind)
}
func cloneItem(item ActivityItem) ActivityItem {
	item.SessionID = cloneString(item.SessionID)
	item.ApprovalID = cloneString(item.ApprovalID)
	return item
}
func (a *Activity) Recent(agent string, limit int) []ActivityItem {
	return a.RecentAfter(agent, 0, limit)
}
func (a *Activity) RecentAfter(agent string, after uint64, limit int) []ActivityItem {
	out := []ActivityItem{}
	a.mu.Lock()
	defer a.mu.Unlock()
	ring := a.rings[agent]
	if ring == nil || limit <= 0 {
		return out
	}
	for i := 0; i < ring.size && len(out) < limit; i++ {
		item := ring.items[(ring.head+ring.size-1-i)%activityCapacity]
		if item.Seq <= after {
			break
		}
		out = append(out, cloneItem(item))
	}
	return out
}
func (a *Activity) WaitingApprovalIDs(agent string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, item := range a.Recent(agent, activityCapacity) {
		if item.Kind == "approval_waiting" && item.ApprovalID != nil && !seen[*item.ApprovalID] {
			out = append(out, *item.ApprovalID)
			seen[*item.ApprovalID] = true
		}
	}
	return out
}
func (a *Activity) Clear(agent string) { a.mu.Lock(); delete(a.rings, agent); a.mu.Unlock() }
