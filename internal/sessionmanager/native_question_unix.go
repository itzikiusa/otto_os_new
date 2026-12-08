//go:build darwin || linux

package sessionmanager

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/codexapp"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

const nativeMaxQuestions = 16

func nativeRequestKey(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 1024 || !json.Valid(raw) {
		return "", failure(core.Conflict, "invalid native request identity")
	}
	var text string
	if raw[0] == '"' {
		if json.Unmarshal(raw, &text) != nil {
			return "", failure(core.Conflict, "invalid native request identity")
		}
		return "s:" + text, nil
	}
	n, e := strconv.ParseInt(string(raw), 10, 64)
	if e != nil {
		return "", failure(core.Conflict, "invalid native request identity")
	}
	return "n:" + strconv.FormatInt(n, 10), nil
}
func nativeRequestHandle(id string, epoch uint64, key, logical string) string {
	raw, _ := json.Marshal([]string{id, strconv.FormatUint(epoch, 10), key, logical})
	sum := sha256.Sum256(raw)
	return "nr_" + hex.EncodeToString(sum[:])
}
func validNativeText(s string, max int, empty bool) bool {
	return (empty || len(s) > 0) && len(s) <= max && utf8.ValidString(s)
}
func (m *Manager) acceptNativeRequest(ctx context.Context, row sessionmodel.Session, s *sessionState, g *nativeGeneration, message codexapp.Message) error {
	if message.Method != "item/tool/requestUserInput" || g.experimental == nil {
		return failure(core.Conflict, "native request method is not supported by this protocol profile")
	}
	if len(message.Params) > 128*1024 {
		return failure(core.Conflict, "native question request exceeds display limit")
	}
	key, e := nativeRequestKey(message.ID)
	if e != nil {
		return e
	}
	var wire struct {
		Thread    string `json:"threadId"`
		Turn      string `json:"turnId"`
		Item      string `json:"itemId"`
		Blocking  *bool  `json:"isBlocking"`
		Questions []struct {
			ID       string                 `json:"id"`
			Header   string                 `json:"header"`
			Question string                 `json:"question"`
			Other    bool                   `json:"isOther"`
			Secret   bool                   `json:"isSecret"`
			Options  []NativeQuestionOption `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(message.Params, &wire) != nil || wire.Blocking == nil || !validNativeText(wire.Thread, 256, false) || !validNativeText(wire.Turn, 256, false) || !validNativeText(wire.Item, 256, false) || len(wire.Questions) == 0 || len(wire.Questions) > nativeMaxQuestions {
		return failure(core.Conflict, "malformed native question request")
	}
	questions := make([]NativeQuestion, 0, len(wire.Questions))
	seen := map[string]bool{}
	for _, q := range wire.Questions {
		if !validNativeText(q.ID, 256, false) || seen[q.ID] || !validNativeText(q.Header, 256, false) || !validNativeText(q.Question, 8192, false) || len(q.Options) > 32 {
			return failure(core.Conflict, "malformed native question fields")
		}
		seen[q.ID] = true
		labels := map[string]bool{}
		for _, option := range q.Options {
			if !validNativeText(option.Label, 256, false) || labels[option.Label] || !validNativeText(option.Description, 2048, true) {
				return failure(core.Conflict, "malformed native question options")
			}
			labels[option.Label] = true
		}
		questions = append(questions, NativeQuestion{ID: q.ID, Header: q.Header, Question: q.Question, Other: q.Other, Secret: q.Secret, Options: append([]NativeQuestionOption{}, q.Options...)})
	}
	logical := message.Method + ":" + wire.Item
	return m.withNativeWriter(ctx, func(ctx context.Context) error {
		if m.sessions[row.ID] != s || !nativeAliveLocked(s) || s.native != g || s.nativeEpoch != g.epoch {
			return failure(core.Conflict, "native request generation is no longer current")
		}
		state, e := m.repo.NativeState(ctx, row.ID)
		if e != nil {
			return e
		}
		if state.ThreadID != wire.Thread || state.ActiveTurnID != wire.Turn || state.Phase != "working" {
			return failure(core.Conflict, "native question does not belong to the current thread and active turn")
		}
		if len(g.requests) >= 16 {
			return failure(core.Conflict, "native pending request limit reached")
		}
		for _, pending := range g.requests {
			if pending.key == key || pending.logical == logical {
				return failure(core.Conflict, "duplicate live native request identity")
			}
		}
		fresh, e := m.repo.Get(ctx, row.ID)
		if e != nil {
			return e
		}
		revision, notice, e := m.repo.RecordNativeQuestion(ctx, row.ID, g.epoch, wire.Thread, wire.Turn, logical, turnAttentionWanted(fresh))
		if e != nil {
			return e
		}
		handle := nativeRequestHandle(row.ID, g.epoch, key, logical)
		request := &nativePendingRequest{key: key, logical: logical, rawID: append(json.RawMessage(nil), message.ID...), view: NativeRequestSnapshot{ID: handle, Kind: "question", Epoch: strconv.FormatUint(g.epoch, 10), Revision: strconv.FormatUint(revision, 10), ThreadID: wire.Thread, TurnID: wire.Turn, ItemID: wire.Item, State: "pending", Blocking: *wire.Blocking, Questions: questions}}
		g.requests[handle] = request
		m.publishNativeAttentionLocked(ctx, fresh, s, g, notice, s.inputEpoch)
		m.publishNativeControlLocked(ctx, row.ID, s, g)
		return nil
	})
}
func (m *Manager) resolveNativeRequest(ctx context.Context, row sessionmodel.Session, s *sessionState, g *nativeGeneration, params json.RawMessage) error {
	var wire struct {
		Thread    string          `json:"threadId"`
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &wire) != nil || wire.Thread == "" {
		return failure(core.Conflict, "malformed native request resolution")
	}
	key, e := nativeRequestKey(wire.RequestID)
	if e != nil {
		return e
	}
	return m.withNativeWriter(ctx, func(ctx context.Context) error {
		if m.sessions[row.ID] != s || !nativeAliveLocked(s) || s.native != g || s.nativeEpoch != g.epoch {
			return nil
		}
		state, e := m.repo.NativeState(ctx, row.ID)
		if e != nil {
			return e
		}
		if state.ThreadID != wire.Thread {
			return failure(core.Conflict, "native resolution belongs to another thread")
		}
		for handle, pending := range g.requests {
			if pending.key == key {
				if pending.view.ThreadID != wire.Thread {
					return failure(core.Conflict, "native request identity changed threads")
				}
				if e = m.repo.AdvanceNativeRequestRevision(ctx, row.ID, g.epoch); e != nil {
					return e
				}
				delete(g.requests, handle)
				m.publishNativeControlLocked(ctx, row.ID, s, g)
				return nil
			}
		}
		return nil
	})
}
func validateNativeQuestionAnswers(questions []NativeQuestion, answers map[string][]string) error {
	if len(answers) != len(questions) {
		return failure(core.Invalid, "answers must include every current question exactly once")
	}
	total := 0
	for _, q := range questions {
		values, ok := answers[q.ID]
		if !ok || len(values) == 0 || len(values) > 16 {
			return failure(core.Invalid, "invalid native question answer count")
		}
		seen := map[string]bool{}
		for _, value := range values {
			if !validNativeText(value, 8192, false) || seen[value] {
				return failure(core.Invalid, "invalid native question answer text")
			}
			seen[value] = true
			total += len(value)
			if len(q.Options) > 0 && !q.Other {
				valid := false
				for _, option := range q.Options {
					if value == option.Label {
						valid = true
						break
					}
				}
				if !valid {
					return failure(core.Invalid, "answer must select an offered option")
				}
			}
		}
	}
	if total > 64*1024 {
		return failure(core.Invalid, "native question answers exceed aggregate limit")
	}
	return nil
}
func (m *Manager) HumanAnswerNativeQuestionsChecked(ctx context.Context, id, user string, scoped bool, epoch uint64, handle string, answers map[string][]string, reauthorize func(context.Context) error) error {
	if ctx == nil || !auth.RequestIsPerson(ctx) || scoped {
		return failure(core.Forbidden, "native decisions require a human credential without share scope")
	}
	if len(handle) != 67 || handle[:3] != "nr_" {
		return failure(core.Conflict, "native request is not current")
	}
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return e
	}
	m.mu.Lock()
	g := s.native
	var pending *nativePendingRequest
	if g != nil && m.sessions[id] == s && nativeAliveLocked(s) && g.epoch == epoch {
		pending = g.requests[handle]
	}
	if pending == nil || pending.view.State != "pending" {
		m.mu.Unlock()
		return failure(core.Conflict, "native request is absent or no longer pending")
	}
	questions := copyNativeRequest(pending.view).Questions
	turn := pending.view.TurnID
	m.mu.Unlock()
	if e = validateNativeQuestionAnswers(questions, answers); e != nil {
		return e
	}
	a, e := m.nativeAdmission(ctx, id, user, scoped, epoch, reauthorize, func(n sessionsrepo.NativeState) error {
		if n.Phase != "working" || n.ActiveTurnID != turn {
			return failure(core.Conflict, "native question turn is no longer active")
		}
		return nil
	})
	if e != nil {
		return e
	}
	if a.slot != s || a.generation != g || g.experimental == nil {
		return failure(core.Conflict, "native question generation changed")
	}
	result := map[string]any{}
	for key, values := range answers {
		result[key] = map[string]any{"answers": append([]string(nil), values...)}
	}
	callCtx, cancel := context.WithTimeout(ctx, nativeControlTimeout)
	defer cancel()
	claimed := false
	e = a.client.RespondChecked(callCtx, pending.rawID, map[string]any{"answers": result}, func(writeCtx context.Context) (func(), error) {
		if !auth.RequestIsPerson(writeCtx) || scoped {
			return nil, failure(core.Forbidden, "native decision rights changed")
		}
		release, e := a.acquire(writeCtx)
		if e != nil {
			return nil, e
		}
		m.mu.Lock()
		if m.sessions[id] != s || !nativeAliveLocked(s) || s.native != g || s.nativeEpoch != epoch || g.requests[handle] != pending || pending.view.State != "pending" {
			m.mu.Unlock()
			release()
			return nil, failure(core.Conflict, "native question is no longer pending")
		}
		pending.view.State = "submitting"
		claimed = true
		m.mu.Unlock()
		return release, nil
	})
	if e != nil {
		var uncertain *codexapp.DeliveryError
		if errors.As(e, &uncertain) {
			m.failNativeControl(a, true)
			return e
		}
		if claimed {
			m.mu.Lock()
			if m.sessions[id] == s && s.native == g && g.requests[handle] == pending && pending.view.State == "submitting" {
				pending.view.State = "pending"
			}
			m.mu.Unlock()
		}
		if errors.Is(e, codexapp.ErrUnknownRequest) {
			return failure(core.Conflict, "native question is absent or already being answered")
		}
		return e
	}
	// A physical response is not a server resolution. Preserve submitted until
	// actual typed resolution/terminal/retirement removes this exact entry.
	e = m.withNativeWriter(context.WithoutCancel(ctx), func(ctx context.Context) error {
		if m.sessions[id] != s || s.native != g || s.nativeEpoch != epoch || g.requests[handle] != pending {
			return nil
		}
		if pending.view.State == "submitting" {
			if e := m.repo.AdvanceNativeRequestRevision(ctx, id, epoch); e != nil {
				return e
			}
			pending.view.State = "submitted"
		}
		m.publishNativeControlLocked(ctx, id, s, g)
		return nil
	})
	if e != nil {
		m.failNativeControl(a, true)
		return failure(core.Conflict, "native answer was sent but state reconciliation failed")
	}
	return nil
}
