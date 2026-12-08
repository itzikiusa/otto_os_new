package sessionmanager

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"

	"otto/internal/auth"
	"otto/internal/core"
)

type NativeQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}
type NativeQuestion struct {
	ID       string                 `json:"id"`
	Header   string                 `json:"header"`
	Question string                 `json:"question"`
	Other    bool                   `json:"is_other"`
	Secret   bool                   `json:"is_secret"`
	Options  []NativeQuestionOption `json:"options"`
}
type NativeRequestSnapshot struct {
	ID        string           `json:"request_id"`
	Kind      string           `json:"kind"`
	Epoch     string           `json:"epoch"`
	Revision  string           `json:"revision"`
	ThreadID  string           `json:"thread_id"`
	TurnID    string           `json:"turn_id"`
	ItemID    string           `json:"item_id"`
	State     string           `json:"state"`
	Blocking  bool             `json:"is_blocking"`
	Questions []NativeQuestion `json:"questions"`
}
type NativeRequestsSnapshot struct {
	SessionID string                  `json:"session_id"`
	Epoch     string                  `json:"epoch"`
	Revision  string                  `json:"revision"`
	Requests  []NativeRequestSnapshot `json:"requests"`
}

// Only display data and protocol identity live here. Answers never become a
// field on a pending request or generation and are never serialized to state.
type nativePendingRequest struct {
	view    NativeRequestSnapshot
	rawID   json.RawMessage
	key     string
	logical string
}

func copyNativeRequest(v NativeRequestSnapshot) NativeRequestSnapshot {
	v.Questions = append([]NativeQuestion(nil), v.Questions...)
	for i := range v.Questions {
		v.Questions[i].Options = append([]NativeQuestionOption{}, v.Questions[i].Options...)
	}
	return v
}
func (m *Manager) NativeRequests(ctx context.Context, id string) (NativeRequestsSnapshot, error) {
	out := NativeRequestsSnapshot{SessionID: id, Epoch: "0", Revision: "0", Requests: []NativeRequestSnapshot{}}
	if ctx == nil || !auth.RequestIsPerson(ctx) {
		return out, failure(core.Forbidden, "native request content requires a human credential")
	}
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return out, e
	}
	if !isNativeSession(row) {
		return out, failure(core.Conflict, "session has no native request profile")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n, e := m.repo.NativeState(ctx, id)
	if e != nil {
		return out, e
	}
	out.Epoch, out.Revision = strconv.FormatUint(n.Epoch, 10), strconv.FormatUint(n.Revision, 10)
	s := m.sessions[id]
	if row.Archived || !nativeAliveLocked(s) || s.nativeEpoch != n.Epoch {
		return out, nil
	}
	for _, request := range s.native.requests {
		out.Requests = append(out.Requests, copyNativeRequest(request.view))
	}
	sort.Slice(out.Requests, func(i, j int) bool { return out.Requests[i].ID < out.Requests[j].ID })
	return out, nil
}
