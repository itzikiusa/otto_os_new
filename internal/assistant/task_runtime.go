package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"otto/internal/assistantrepo"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/serdejson"
)

// Tasks borrows the shared thread service and repository. Creation and agent
// updates are synchronous; the reminder/delegation supervisor owns its own
// later admission and shutdown rather than detaching request work here.
type Tasks struct{ threads *Threads }

func NewTasks(threads *Threads) (*Tasks, error) {
	if threads == nil {
		return nil, errors.New("assistant tasks: shared threads required")
	}
	return &Tasks{threads: threads}, nil
}

type CreateTaskReq struct {
	Kind     string  `json:"kind"`
	Title    string  `json:"title"`
	Detail   *string `json:"detail"`
	ThreadID *string `json:"thread_id"`
	RunAt    *string `json:"run_at"`
	Timezone *string `json:"timezone"`
	Origin   *string `json:"origin"`
}

// ResolveRunAt preserves the shared source once-cadence parser, including local
// DST resolution, and the separate one-minute reminder typo tolerance.
func ResolveRunAt(raw, tz string, now chronotime.Time) (json.RawMessage, chronotime.Time, error) {
	spec := wire(map[string]any{"cadence": "once", "run_at": strings.TrimSpace(raw)})
	if e := cadence.ValidateAt(spec, now); e != nil {
		return nil, chronotime.Time{}, errors.New(e.Error())
	}
	at := cadence.OnceAt(spec, cadence.TaskTZ(tz))
	if at == nil {
		return nil, chronotime.Time{}, errors.New("run_at is not a valid time")
	}
	before, e := now.CheckedAdd(chronotime.DeltaFromDuration(-time.Minute))
	if e != nil {
		return nil, chronotime.Time{}, e
	}
	if at.Before(before) {
		return nil, chronotime.Time{}, errors.New("run_at is in the past")
	}
	return spec, *at, nil
}
func validTimezone(name string) bool {
	if name == "" || name == "Local" {
		return false
	}
	_, e := time.LoadLocation(name)
	return e == nil
}
func localTimezone() string {
	if tz, ok := os.LookupEnv("TZ"); ok {
		tz = strings.TrimLeft(strings.TrimSpace(tz), ":")
		if validTimezone(tz) {
			return tz
		}
	}
	if path, e := os.Readlink("/etc/localtime"); e == nil {
		if _, tz, ok := strings.Cut(path, "zoneinfo/"); ok && validTimezone(tz) {
			return tz
		}
	}
	return "UTC"
}
func checkTimezone(raw string) (string, error) {
	tz := strings.TrimSpace(raw)
	if tz == "" {
		return localTimezone(), nil
	}
	if !validTimezone(tz) {
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown timezone '%s'", raw)}
	}
	return tz, nil
}
func (s *Tasks) Create(ctx context.Context, owner string, req CreateTaskReq, fromAgent bool) (assistantrepo.Task, error) {
	if e := checkText("title", req.Title, 2000); e != nil {
		return assistantrepo.Task{}, e
	}
	if req.ThreadID != nil {
		if _, e := s.threads.repo.GetThread(ctx, owner, *req.ThreadID); e != nil {
			return assistantrepo.Task{}, e
		}
	}
	origin := "thread"
	if req.Origin != nil {
		origin = *req.Origin
	}
	detail := ""
	if req.Detail != nil {
		detail = *req.Detail
	}
	in := assistantrepo.NewTask{OwnerUserID: owner, ThreadID: cloneString(req.ThreadID), Kind: req.Kind, Title: strings.TrimSpace(req.Title), Detail: detail, Origin: origin}
	text := ""
	switch req.Kind {
	case "reminder":
		if req.RunAt == nil {
			return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "a reminder needs run_at"}
		}
		tzraw := ""
		if req.Timezone != nil {
			tzraw = *req.Timezone
		}
		tz, e := checkTimezone(tzraw)
		if e != nil {
			return assistantrepo.Task{}, e
		}
		spec, at, e := ResolveRunAt(*req.RunAt, tz, chronotime.Now())
		if e != nil {
			return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: e.Error()}
		}
		stamp := at.RFC3339()
		in.State = "queued"
		in.RunAt = &stamp
		in.Timezone = tz
		in.Schedule = spec
		text = "Reminder set: " + in.Title + " (" + strings.TrimSpace(*req.RunAt) + ")"
	case "task":
		in.State = "queued"
		if fromAgent {
			in.State = "running"
			if req.ThreadID != nil {
				in.ThreadExecutionID = ExecutionID(*req.ThreadID)
			}
		}
		text = "Task: " + in.Title
	default:
		return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("kind must be task|reminder (got '%s')", req.Kind)}
	}
	row, e := s.threads.repo.CreateTask(ctx, in)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	s.emitTaskOnly(row)
	if row.ThreadID != nil {
		s.threads.systemTurn(ctx, owner, *row.ThreadID, row.Kind, text, wire(map[string]any{"task_id": row.ID}))
	}
	return row, nil
}

type taskMutex struct {
	token chan struct{}
	refs  int
}

var taskMutexes = struct {
	sync.Mutex
	entries map[string]*taskMutex
}{entries: map[string]*taskMutex{}}

// References include queued waiters so the map entry cannot split concurrent
// transitions. The final holder/waiter removes it, matching source KeyedLocks.
func lockTask(ctx context.Context, id string) (func(), error) {
	taskMutexes.Lock()
	m := taskMutexes.entries[id]
	if m == nil {
		m = &taskMutex{token: make(chan struct{}, 1)}
		m.token <- struct{}{}
		taskMutexes.entries[id] = m
	}
	m.refs++
	taskMutexes.Unlock()
	drop := func() {
		taskMutexes.Lock()
		m.refs--
		if m.refs == 0 {
			delete(taskMutexes.entries, id)
		}
		taskMutexes.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-m.token:
	}
	var once sync.Once
	return func() { once.Do(func() { m.token <- struct{}{}; drop() }) }, nil
}
func needsKind(task assistantrepo.Task) *string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(task.NeedsYou, &obj) != nil {
		return nil
	}
	var kind string
	if json.Unmarshal(obj["kind"], &kind) != nil {
		return nil
	}
	return &kind
}
func (s *Tasks) AgentUpdate(ctx context.Context, owner string, callerThread *string, id, state string, result json.RawMessage, question *string, options json.RawMessage) (assistantrepo.Task, error) {
	switch state {
	case "running", "needs_you", "done", "failed":
	default:
		return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "state must be running|needs_you|done|failed"}
	}
	release, e := lockTask(ctx, id)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	defer release()
	needs := json.RawMessage("null")
	if state == "needs_you" {
		if question == nil || strings.TrimSpace(*question) == "" {
			return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "needs_you requires a question"}
		}
		opts := []string{}
		if len(options) > 0 {
			raw, err := serdejson.ParseField(options, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}})
			if err == nil {
				_ = json.Unmarshal(raw, &opts)
			}
		}
		if len(opts) > 8 {
			opts = opts[:8]
		}
		needs = wire(map[string]any{"kind": "question", "prompt": strings.TrimSpace(*question), "options": opts})
	}
	prior, e := s.threads.repo.GetTask(ctx, owner, id)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	if !sameString(prior.ThreadID, callerThread) {
		return assistantrepo.Task{}, core.Error{Kind: core.Forbidden, Detail: "the task belongs to another thread"}
	}
	kind := needsKind(prior)
	if prior.Kind == "approval" || (kind != nil && *kind == "approval") {
		return assistantrepo.Task{}, core.Error{Kind: core.Forbidden, Detail: "an approval is decided from its card"}
	}
	if kind != nil && *kind == "takeover" {
		return assistantrepo.Task{}, core.Error{Kind: core.Conflict, Detail: "the user has control of this task"}
	}
	switch prior.State {
	case "done", "failed", "cancelled":
		return assistantrepo.Task{}, core.Error{Kind: core.Conflict, Detail: "task is already " + prior.State}
	}
	var execution *string
	if state == "running" && callerThread != nil {
		execution = ExecutionID(*callerThread)
		if execution == nil {
			return assistantrepo.Task{}, core.Error{Kind: core.Conflict, Detail: "the calling thread has no active execution"}
		}
	}
	updated, e := s.threads.repo.SetTaskStateWithExecution(ctx, id, state, needs, result, execution)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	s.emitTaskOnly(updated)
	if (prior.State == "needs_you") != (updated.State == "needs_you") {
		s.emitNeeds(ctx, updated)
	}
	if updated.ThreadID != nil && state != "running" {
		text := "Failed: " + updated.Title
		if state == "done" {
			text = "Done: " + updated.Title
		} else if state == "needs_you" {
			text = "Needs you: " + strings.TrimSpace(*question)
		}
		s.threads.systemTurn(ctx, owner, *updated.ThreadID, "task", text, wire(map[string]any{"task_id": updated.ID}))
	}
	return updated, nil
}
func sameString(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (s *Tasks) emitTaskOnly(row assistantrepo.Task) {
	_, _ = s.threads.o.Events.Publish(events.AssistantTaskUpdate{UserID: row.OwnerUserID, Task: wire(row)})
}
func (s *Tasks) emitNeeds(ctx context.Context, row assistantrepo.Task) {
	count, _ := s.threads.repo.CountNeedsYou(ctx, row.OwnerUserID)
	_, _ = s.threads.o.Events.Publish(events.AssistantNeedsYou{UserID: row.OwnerUserID, Task: wire(row), OpenCount: count})
}
