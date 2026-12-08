package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"otto/internal/assistantrepo"
	"otto/internal/core"
	"otto/internal/memory"
)

const MemoryCollection = "assistant"
const MaxMemoryBytes = 4 * 1024
const MaxForget = 10

// Memories borrows the daemon's shared workspace-memory service and thread
// event publisher. It starts no worker and does not own either dependency.
type Memories struct {
	facts   *memory.Service
	threads *Threads
}

func NewMemories(facts *memory.Service, threads *Threads) (*Memories, error) {
	if facts == nil || threads == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "assistant memory requires shared memory and threads"}
	}
	return &Memories{facts: facts, threads: threads}, nil
}

type MemorySave struct {
	Text       string
	Kind       *string
	Tags       []string
	SourceKind string
	SourceRef  *string
	Pending    bool
}
type MemorySource struct {
	Kind     string  `json:"kind"`
	ThreadID *string `json:"thread_id"`
	File     *string `json:"file"`
}
type AssistantMemory struct {
	ID        string       `json:"id"`
	Text      string       `json:"text"`
	Kind      string       `json:"kind"`
	Tags      []string     `json:"tags"`
	State     string       `json:"state"`
	Source    MemorySource `json:"source"`
	CreatedAt string       `json:"created_at"`
	UpdatedAt string       `json:"updated_at"`
}

func StoryOf(owner string) string { return "user:" + owner }
func memoryOwned(row memory.Memory, owner string) bool {
	return row.Collection == MemoryCollection && row.CreatedBy == owner && row.StoryID != nil && *row.StoryID == StoryOf(owner)
}
func MemoryToWire(row memory.Memory) AssistantMemory {
	kind := row.SourceKind
	switch kind {
	case "agent", "user", "hermes":
	default:
		kind = "user"
	}
	source := MemorySource{Kind: kind}
	if kind == "hermes" {
		source.File = cloneString(row.SourceRef)
	} else {
		source.ThreadID = cloneString(row.SourceRef)
	}
	state := "accepted"
	if row.State == "suggested" {
		state = "pending"
	}
	return AssistantMemory{ID: row.ID, Text: row.Body, Kind: row.Kind, Tags: append([]string{}, row.Tags...), State: state, Source: source, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}
func memoryTitle(text string) string {
	line := strings.SplitN(text, "\n", 2)[0]
	line = strings.TrimSpace(line)
	chars := []rune(line)
	if len(chars) > 80 {
		chars = chars[:80]
	}
	if len(chars) == 0 {
		return "memory"
	}
	return string(chars)
}
func (s *Memories) Save(ctx context.Context, owner string, in MemorySave) (memory.Memory, error) {
	if e := checkText("text", in.Text, MaxMemoryBytes); e != nil {
		return memory.Memory{}, e
	}
	kind := "fact"
	if in.Kind != nil && strings.TrimSpace(*in.Kind) != "" {
		kind = strings.TrimSpace(*in.Kind)
	}
	tags := append([]string{}, in.Tags...)
	if len(tags) > 20 {
		tags = tags[:20]
	}
	story := StoryOf(owner)
	body := strings.TrimSpace(in.Text)
	existed, e := s.facts.FindByHash(ctx, "scratch", MemoryCollection, memory.Story, &story, memory.ContentHash(body))
	if e != nil {
		return memory.Memory{}, e
	}
	rows, e := s.facts.Save(ctx, "scratch", owner, []memory.NewMemory{{Collection: MemoryCollection, RecordType: "item", Scope: memory.Story, StoryID: &story, Kind: kind, Title: memoryTitle(in.Text), Body: body, Entities: []string{}, Tags: tags, SourceKind: in.SourceKind, SourceRef: cloneString(in.SourceRef), Refs: []memory.MemoryRef{}, Visibility: "private"}})
	if e != nil {
		return memory.Memory{}, e
	}
	if len(rows) == 0 {
		return memory.Memory{}, core.Error{Kind: core.Internal, Detail: "memory save returned nothing"}
	}
	row := rows[0]
	if in.Pending && existed == nil && row.State != "suggested" {
		return s.facts.SetState(ctx, "scratch", row.ID, "suggested")
	}
	return row, nil
}
func (s *Memories) IsDuplicate(ctx context.Context, owner, text string) bool {
	story := StoryOf(owner)
	row, e := s.facts.FindByHash(ctx, "scratch", MemoryCollection, memory.Story, &story, memory.ContentHash(strings.TrimSpace(text)))
	return e == nil && row != nil
}
func (s *Memories) List(ctx context.Context, owner string, q *string, limit int64) ([]memory.Memory, []memory.Memory, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	story := StoryOf(owner)
	collection := MemoryCollection
	rows := []memory.Memory{}
	if q != nil && strings.TrimSpace(*q) != "" {
		text := strings.TrimSpace(*q)
		hits, e := s.facts.Search(ctx, "scratch", memory.MemoryQuery{Text: &text, Collection: &collection, StoryID: &story, K: uint64(limit), Viewer: &owner})
		if e != nil {
			return nil, nil, e
		}
		for _, h := range hits {
			rows = append(rows, h.Memory)
		}
	} else {
		var e error
		rows, e = s.facts.List(ctx, "scratch", memory.ListFilter{Collection: &collection, StoryID: &story, Limit: limit, Viewer: &owner})
		if e != nil {
			return nil, nil, e
		}
	}
	accepted, pending := []memory.Memory{}, []memory.Memory{}
	for _, row := range rows {
		if !memoryOwned(row, owner) || !row.Active {
			continue
		}
		if row.State == "suggested" {
			pending = append(pending, row)
		} else {
			accepted = append(accepted, row)
		}
	}
	return accepted, pending, nil
}
func (s *Memories) GetOwned(ctx context.Context, owner, id string) (memory.Memory, error) {
	row, e := s.facts.Get(ctx, "scratch", id)
	if e != nil {
		return memory.Memory{}, e
	}
	if !memoryOwned(row, owner) {
		return memory.Memory{}, core.Error{Kind: core.NotFound, Detail: "memory"}
	}
	return row, nil
}
func (s *Memories) ForgetOne(ctx context.Context, owner, id string) (string, error) {
	if _, e := s.GetOwned(ctx, owner, id); e != nil {
		return "", e
	}
	r, e := s.facts.SoftForget(ctx, "scratch", id)
	return r.UndoToken, e
}
func (s *Memories) ForgetMatching(ctx context.Context, owner, query string) ([]memory.Memory, []string, error) {
	if e := checkText("query", query, 1024); e != nil {
		return nil, nil, e
	}
	text := strings.TrimSpace(query)
	story := StoryOf(owner)
	collection := MemoryCollection
	hits, e := s.facts.Search(ctx, "scratch", memory.MemoryQuery{Text: &text, Collection: &collection, StoryID: &story, K: MaxForget, Viewer: &owner})
	if e != nil {
		return nil, nil, e
	}
	gone, tokens := []memory.Memory{}, []string{}
	for i, h := range hits {
		if i >= MaxForget {
			break
		}
		if !memoryOwned(h.Memory, owner) || !h.Memory.Active {
			continue
		}
		if r, e := s.facts.SoftForget(ctx, "scratch", h.Memory.ID); e == nil {
			gone = append(gone, h.Memory)
			tokens = append(tokens, r.UndoToken)
		}
	}
	return gone, tokens, nil
}

// Source restores by the opaque secret first, then withholds any other owner's
// row. Prechecking ownership would alter the existing token semantics.
func (s *Memories) Undo(ctx context.Context, owner, token string) (memory.Memory, error) {
	row, e := s.facts.UndoForget(ctx, "scratch", token)
	if e != nil {
		return memory.Memory{}, e
	}
	if !memoryOwned(row, owner) {
		return memory.Memory{}, core.Error{Kind: core.NotFound, Detail: "memory"}
	}
	return row, nil
}
func (s *Memories) Accept(ctx context.Context, owner, id string) (memory.Memory, error) {
	if _, e := s.GetOwned(ctx, owner, id); e != nil {
		return memory.Memory{}, e
	}
	row, e := s.facts.SetState(ctx, "scratch", id, "accepted")
	if e != nil {
		return memory.Memory{}, e
	}
	s.SettleReview(ctx, owner, id, "accepted")
	return row, nil
}
func (s *Memories) SettleReview(ctx context.Context, owner, id, outcome string) {
	tasks, e := s.threads.repo.NeedsYou(ctx, owner)
	if e != nil {
		return
	}
	for _, task := range tasks {
		var data map[string]json.RawMessage
		if task.Kind != "memory_review" || json.Unmarshal(task.NeedsYou, &data) != nil {
			continue
		}
		var mid string
		if json.Unmarshal(data["memory_id"], &mid) != nil || mid != id {
			continue
		}
		if done, e := s.threads.repo.SetTaskState(ctx, task.ID, "done", json.RawMessage("null"), wire(map[string]any{"decision": outcome})); e == nil {
			s.threads.emitTask(ctx, done)
		}
	}
}
func (s *Memories) RememberFromAgent(ctx context.Context, owner string, thread *string, text string, kind *string, tags []string) (memory.Memory, bool, error) {
	settings, _ := s.threads.LoadSettings(ctx, owner)
	row, e := s.Save(ctx, owner, MemorySave{Text: text, Kind: kind, Tags: tags, SourceKind: "agent", SourceRef: thread, Pending: settings.MemoryApproval})
	if e != nil {
		return memory.Memory{}, false, e
	}
	pending := row.State == "suggested"
	if thread != nil {
		label, action := "Remembered", "remembered"
		var undo any = map[string]any{"kind": "delete", "memory_id": row.ID}
		if pending {
			label, action = "Wants to remember", "pending"
			undo = nil
		}
		s.threads.systemTurn(ctx, owner, *thread, "memory", label+": "+memoryTitle(row.Body), wire(map[string]any{"action": action, "memory_ids": []string{row.ID}, "undo": undo}))
	}
	if pending {
		task, e := s.threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, ThreadID: thread, Kind: "memory_review", State: "needs_you", Title: "Remember: " + memoryTitle(row.Body), Detail: row.Body, Origin: "thread", NeedsYou: wire(map[string]any{"kind": "memory", "prompt": "Otto wants to remember: “" + memoryTitle(row.Body) + "”", "memory_id": row.ID})})
		if e != nil {
			return memory.Memory{}, false, e
		}
		s.threads.emitTask(ctx, task)
	}
	return row, pending, nil
}
func (s *Memories) ForgotChip(ctx context.Context, owner, thread string, gone []memory.Memory, tokens []string) {
	text := "Nothing to forget — no matching memories."
	if len(gone) == 1 {
		text = "Forgot: " + memoryTitle(gone[0].Body)
	} else if len(gone) > 1 {
		text = fmt.Sprintf("Forgot %d memories", len(gone))
	}
	ids := []string{}
	for _, row := range gone {
		ids = append(ids, row.ID)
	}
	var undo any
	if len(tokens) > 0 {
		undo = map[string]any{"kind": "restore", "undo_tokens": tokens}
	}
	s.threads.systemTurn(ctx, owner, thread, "memory", text, wire(map[string]any{"action": "forgot", "memory_ids": ids, "undo": undo}))
}
