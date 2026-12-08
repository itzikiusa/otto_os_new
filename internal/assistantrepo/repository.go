package assistantrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type Repo struct{ store *state.Store }

func New(store *state.Store) *Repo { return &Repo{store} }
func now() string                  { return chronotime.Now().RFC3339() }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func checkSlot(slot *int64) error {
	if slot != nil && (*slot < 1 || *slot > 4) {
		return invalid("space_slot must be 1..4 (or null)")
	}
	return nil
}
func canonical(raw []byte) json.RawMessage {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return nil
	}
	return b
}

// Source arguments are serde_json::Value, not unchecked JSON text. Materialize
// their duplicate/numeric identity before SQLite sees json_extract semantics.
func jsonValues(raws ...json.RawMessage) ([]any, error) {
	out := make([]any, len(raws))
	for i, raw := range raws {
		if raw == nil {
			continue
		}
		value := canonical(raw)
		if value == nil {
			return nil, invalid("invalid assistant JSON value")
		}
		out[i] = string(value)
	}
	return out, nil
}

// Explicit SQLx storage-type checks prevent database/sql's coercions from
// accepting BLOB strings or string integers the source row mapper cannot read.
type text struct {
	value  *string
	option **string
}

func (t text) Scan(v any) error {
	if v == nil && t.option != nil {
		*t.option = nil
		return nil
	}
	s, ok := v.(string)
	if !ok || !utf8.ValidString(s) {
		return fmt.Errorf("invalid SQLite String %T", v)
	}
	if t.option != nil {
		*t.option = &s
	} else {
		*t.value = s
	}
	return nil
}

type integer struct {
	value  *int64
	option **int64
}

func (i integer) Scan(v any) error {
	if v == nil && i.option != nil {
		*i.option = nil
		return nil
	}
	n, ok := v.(int64)
	if !ok {
		return fmt.Errorf("invalid SQLite i64 %T", v)
	}
	if i.option != nil {
		*i.option = &n
	} else {
		*i.value = n
	}
	return nil
}

type scanner interface{ Scan(...any) error }

const threadColumns = "id,owner_user_id,space_slot,title,provider,model,account_id,route_pinned,session_id,incognito,failover_choice,last_turn_at,created_at,updated_at"
const turnColumns = "id,thread_id,role,kind,text,provider,model,route_reason,session_id,attachments_json,data_json,created_at"
const taskColumns = "id,owner_user_id,thread_id,kind,state,title,detail,origin,run_at,timezone,schedule_json,schedule_id,agent_id,agent_run_id,needs_you_json,result_json,created_at,updated_at,finished_at,thread_execution_id"

func scanThread(row scanner) (Thread, error) {
	var t Thread
	var pin, incognito int64
	e := row.Scan(text{value: &t.ID}, text{value: &t.OwnerUserID}, integer{option: &t.SpaceSlot}, text{value: &t.Title}, text{value: &t.Provider}, text{option: &t.Model}, text{option: &t.AccountID}, integer{value: &pin}, text{option: &t.SessionID}, integer{value: &incognito}, text{value: &t.FailoverChoice}, text{option: &t.LastTurnAt}, text{value: &t.CreatedAt}, text{value: &t.UpdatedAt})
	t.RoutePinned = pin != 0
	t.Incognito = incognito != 0
	t.Status = "asleep"
	return t, e
}
func scanTurn(row scanner) (Turn, error) {
	var t Turn
	var attachments string
	var data *string
	e := row.Scan(text{value: &t.ID}, text{value: &t.ThreadID}, text{value: &t.Role}, text{value: &t.Kind}, text{value: &t.Text}, text{option: &t.Provider}, text{option: &t.Model}, text{option: &t.RouteReason}, text{option: &t.SessionID}, text{value: &attachments}, text{option: &data}, text{value: &t.CreatedAt})
	if e != nil {
		return t, e
	}
	t.Attachments = []Attachment{}
	if parsed, err := decodeAttachments([]byte(attachments)); err == nil {
		t.Attachments = parsed
	}
	if data != nil {
		t.Data = canonical([]byte(*data))
	}
	return t, nil
}
func scanTask(row scanner) (Task, error) {
	var t Task
	var schedule, need, result *string
	e := row.Scan(text{value: &t.ID}, text{value: &t.OwnerUserID}, text{option: &t.ThreadID}, text{value: &t.Kind}, text{value: &t.State}, text{value: &t.Title}, text{value: &t.Detail}, text{value: &t.Origin}, text{option: &t.RunAt}, text{value: &t.Timezone}, text{option: &schedule}, text{option: &t.ScheduleID}, text{option: &t.AgentID}, text{option: &t.AgentRunID}, text{option: &need}, text{option: &result}, text{value: &t.CreatedAt}, text{value: &t.UpdatedAt}, text{option: &t.FinishedAt}, text{option: &t.ThreadExecutionID})
	if schedule != nil {
		t.Schedule = canonical([]byte(*schedule))
	}
	if need != nil {
		t.NeedsYou = canonical([]byte(*need))
	}
	if result != nil {
		t.Result = canonical([]byte(*result))
	}
	return t, e
}
func decodeAttachments(raw []byte) ([]Attachment, error) {
	schema := serdejson.Schema{Name: "AssistantAttachment", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "path", Kind: serdejson.String, Required: true}, {Name: "mime", Kind: serdejson.String, Required: true}, {Name: "size", Kind: serdejson.Int64, Required: true}}}
	wrapped := append([]byte(`{"items":`), raw...)
	wrapped = append(wrapped, '}')
	_, e := serdejson.Parse(wrapped, serdejson.Schema{Name: "Attachments", Fields: []serdejson.Field{{Name: "items", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &schema}}}})
	if e != nil {
		return nil, e
	}
	var v []Attachment
	e2 := json.Unmarshal(raw, &v)
	return v, e2
}
func (r *Repo) exec(ctx context.Context, label, q string, args ...any) error {
	_, e := r.store.Writer.ExecContext(ctx, q, args...)
	return dbError(label, e)
}
func (r *Repo) threads(ctx context.Context, label, q string, args ...any) ([]Thread, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []Thread{}
	for rows.Next() {
		t, e := scanThread(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, t)
	}
	return out, dbError(label, rows.Err())
}
func (r *Repo) tasks(ctx context.Context, label, q string, args ...any) ([]Task, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, e := scanTask(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, t)
	}
	return out, dbError(label, rows.Err())
}
func (r *Repo) releaseSlot(ctx context.Context, owner string, slot int64) error {
	return r.exec(ctx, "release assistant space slot", "UPDATE assistant_threads SET space_slot = NULL WHERE owner_user_id = ? AND space_slot = ?", owner, slot)
}
func (r *Repo) CreateThread(ctx context.Context, t NewThread) (Thread, error) {
	if e := checkSlot(t.SpaceSlot); e != nil {
		return Thread{}, e
	}
	id, stamp := core.NewID(), now()
	if t.SpaceSlot != nil {
		if e := r.releaseSlot(ctx, t.OwnerUserID, *t.SpaceSlot); e != nil {
			return Thread{}, e
		}
	}
	e := r.exec(ctx, "create assistant thread", `INSERT INTO assistant_threads(id,owner_user_id,space_slot,title,provider,model,account_id,route_pinned,incognito,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, t.OwnerUserID, t.SpaceSlot, t.Title, t.Provider, t.Model, t.AccountID, t.RoutePinned, t.Incognito, stamp, stamp)
	if e != nil {
		return Thread{}, e
	}
	return r.GetThread(ctx, t.OwnerUserID, id)
}
func (r *Repo) GetThread(ctx context.Context, owner, id string) (Thread, error) {
	t, e := scanThread(r.store.Reader.QueryRowContext(ctx, "SELECT "+threadColumns+" FROM assistant_threads WHERE id = ? AND owner_user_id = ?", id, owner))
	return t, dbError("assistant thread", e)
}
func (r *Repo) ListThreads(ctx context.Context, owner string) ([]Thread, error) {
	return r.ListThreadsPage(ctx, owner, 100, 0)
}
func (r *Repo) ListThreadsPage(ctx context.Context, owner string, limit, offset int64) ([]Thread, error) {
	return r.threads(ctx, "list assistant threads", "SELECT "+threadColumns+" FROM assistant_threads WHERE owner_user_id = ? ORDER BY (space_slot IS NULL),space_slot,updated_at DESC,id DESC LIMIT ? OFFSET ?", owner, max(1, min(200, limit)), max(0, offset))
}
func (r *Repo) UpdateThread(ctx context.Context, owner, id string, title *string, slot **int64) (Thread, error) {
	if _, e := r.GetThread(ctx, owner, id); e != nil {
		return Thread{}, e
	}
	if slot != nil {
		if e := checkSlot(*slot); e != nil {
			return Thread{}, e
		}
		if *slot != nil {
			if e := r.releaseSlot(ctx, owner, **slot); e != nil {
				return Thread{}, e
			}
		}
		if e := r.exec(ctx, "slot assistant thread", "UPDATE assistant_threads SET space_slot = ? WHERE id = ?", *slot, id); e != nil {
			return Thread{}, e
		}
	}
	if e := r.exec(ctx, "update assistant thread", "UPDATE assistant_threads SET title = COALESCE(?,title),updated_at = ? WHERE id = ?", title, now(), id); e != nil {
		return Thread{}, e
	}
	return r.GetThread(ctx, owner, id)
}
func (r *Repo) SetThreadSession(ctx context.Context, id string, session *string, provider string, model, account *string) error {
	return r.exec(ctx, "set assistant thread session", "UPDATE assistant_threads SET session_id = ?,provider = ?,model = ?,account_id = ?,updated_at = ? WHERE id = ?", session, provider, model, account, now(), id)
}
func (r *Repo) SetThreadPin(ctx context.Context, id string, pinned bool, provider, model, account *string) error {
	return r.exec(ctx, "pin assistant thread", `UPDATE assistant_threads SET route_pinned = ?,session_id = CASE WHEN ? AND ((? IS NOT NULL AND ? IS NOT provider) OR model IS NOT ? OR account_id IS NOT ?) THEN NULL ELSE session_id END,provider = COALESCE(?,provider),model = CASE WHEN ? THEN ? ELSE model END,account_id = CASE WHEN ? THEN ? ELSE account_id END,updated_at = ? WHERE id = ?`, pinned, pinned, provider, provider, model, account, provider, pinned, model, pinned, account, now(), id)
}
func (r *Repo) SetFailoverChoice(ctx context.Context, id, choice string) error {
	if choice != "ask" && choice != "switch" && choice != "stay" {
		return invalid("failover_choice '" + choice + "'")
	}
	return r.exec(ctx, "set assistant failover choice", "UPDATE assistant_threads SET failover_choice = ?,updated_at = ? WHERE id = ?", choice, now(), id)
}
func (r *Repo) AddTurn(ctx context.Context, t NewTurn) (Turn, error) {
	values, e := jsonValues(t.Data)
	if e != nil {
		return Turn{}, e
	}
	id, stamp := core.NewID(), now()
	kind := t.Kind
	if kind == "" {
		kind = "message"
	}
	attachments := t.Attachments
	if attachments == nil {
		attachments = []Attachment{}
	}
	raw, e := orderedjson.Marshal(attachments)
	if e != nil {
		raw = []byte("[]")
	}
	if e = r.exec(ctx, "add assistant turn", `INSERT INTO assistant_turns(id,thread_id,role,kind,text,provider,model,route_reason,session_id,attachments_json,data_json,source_ref,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, t.ThreadID, t.Role, kind, t.Text, t.Provider, t.Model, t.RouteReason, t.SessionID, string(raw), values[0], t.SourceRef, stamp); e != nil {
		return Turn{}, e
	}
	if e = r.exec(ctx, "touch assistant thread", "UPDATE assistant_threads SET last_turn_at = ?,updated_at = ? WHERE id = ?", stamp, stamp, t.ThreadID); e != nil {
		return Turn{}, e
	}
	return r.GetTurn(ctx, id)
}
func (r *Repo) GetTurn(ctx context.Context, id string) (Turn, error) {
	t, e := scanTurn(r.store.Reader.QueryRowContext(ctx, "SELECT "+turnColumns+" FROM assistant_turns WHERE id = ?", id))
	return t, dbError("assistant turn", e)
}
func (r *Repo) UpsertIndexedTurn(ctx context.Context, t NewTurn) (*Turn, error) {
	if t.SourceRef == nil {
		turn, e := r.AddTurn(ctx, t)
		return &turn, e
	}
	var id, old string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT id,text FROM assistant_turns WHERE thread_id = ? AND source_ref = ?", t.ThreadID, t.SourceRef).Scan(text{value: &id}, text{value: &old})
	if errors.Is(e, sql.ErrNoRows) {
		turn, e := r.AddTurn(ctx, t)
		return &turn, e
	}
	if e != nil {
		return nil, dbError("find indexed assistant turn", e)
	}
	if old == t.Text {
		return nil, nil
	}
	if e = r.exec(ctx, "update indexed assistant turn", "UPDATE assistant_turns SET text = ?,model = COALESCE(?,model) WHERE id = ?", t.Text, t.Model, id); e != nil {
		return nil, e
	}
	turn, e := r.GetTurn(ctx, id)
	return &turn, e
}
func (r *Repo) ListTurns(ctx context.Context, thread string, before *string, limit int64) ([]Turn, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+turnColumns+" FROM assistant_turns WHERE thread_id = ? AND (? IS NULL OR rowid < (SELECT rowid FROM assistant_turns WHERE id = ?)) ORDER BY rowid DESC LIMIT ?", thread, before, before, max(1, min(500, limit)))
	if e != nil {
		return nil, dbError("list assistant turns", e)
	}
	defer rows.Close()
	out := []Turn{}
	for rows.Next() {
		t, e := scanTurn(rows)
		if e != nil {
			return nil, dbError("list assistant turns", e)
		}
		out = append(out, t)
	}
	slices.Reverse(out)
	return out, dbError("list assistant turns", rows.Err())
}
func (r *Repo) CreateTask(ctx context.Context, t NewTask) (Task, error) {
	if !slices.Contains(taskStates, t.State) {
		return Task{}, invalid("task state '" + t.State + "'")
	}
	values, e := jsonValues(t.Schedule, t.NeedsYou)
	if e != nil {
		return Task{}, e
	}
	id, stamp := core.NewID(), now()
	origin := t.Origin
	if origin == "" {
		origin = "thread"
	}
	if e := r.exec(ctx, "create assistant task", `INSERT INTO assistant_tasks(id,owner_user_id,thread_id,kind,state,title,detail,origin,run_at,timezone,schedule_json,agent_id,needs_you_json,created_at,updated_at,thread_execution_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, t.OwnerUserID, t.ThreadID, t.Kind, t.State, t.Title, t.Detail, origin, t.RunAt, t.Timezone, values[0], t.AgentID, values[1], stamp, stamp, t.ThreadExecutionID); e != nil {
		return Task{}, e
	}
	return r.GetTaskAny(ctx, id)
}
func (r *Repo) GetTask(ctx context.Context, owner, id string) (Task, error) {
	t, e := scanTask(r.store.Reader.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM assistant_tasks WHERE id = ? AND owner_user_id = ?", id, owner))
	return t, dbError("assistant task", e)
}
func (r *Repo) GetTaskAny(ctx context.Context, id string) (Task, error) {
	t, e := scanTask(r.store.Reader.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM assistant_tasks WHERE id = ?", id))
	return t, dbError("assistant task", e)
}
func (r *Repo) ListTasks(ctx context.Context, owner string, state, thread *string, limit int64) ([]Task, error) {
	return r.tasks(ctx, "list assistant tasks", "SELECT "+taskColumns+" FROM assistant_tasks WHERE owner_user_id = ? AND (? IS NULL OR state = ?) AND (? IS NULL OR thread_id = ?) ORDER BY rowid DESC LIMIT ?", owner, state, state, thread, thread, max(1, min(500, limit)))
}
func (r *Repo) NeedsYou(ctx context.Context, owner string) ([]Task, error) {
	return r.tasks(ctx, "assistant needs-you", "SELECT "+taskColumns+" FROM assistant_tasks WHERE owner_user_id = ? AND state = 'needs_you' ORDER BY rowid", owner)
}
func (r *Repo) CountNeedsYou(ctx context.Context, owner string) (int64, error) {
	var count int64
	e := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM assistant_tasks WHERE owner_user_id = ? AND state = 'needs_you'", owner).Scan(&count)
	return count, dbError("count assistant needs-you", e)
}
func (r *Repo) SetTaskState(ctx context.Context, id, state string, needs, result json.RawMessage) (Task, error) {
	return r.SetTaskStateWithExecution(ctx, id, state, needs, result, nil)
}
func (r *Repo) SetTaskStateWithExecution(ctx context.Context, id, state string, needs, result json.RawMessage, execution *string) (Task, error) {
	if !slices.Contains(taskStates, state) {
		return Task{}, invalid("task state '" + state + "'")
	}
	values, e := jsonValues(needs, result)
	if e != nil {
		return Task{}, e
	}
	stamp := now()
	var finish any
	if slices.Contains(terminalStates, state) {
		finish = stamp
	}
	var need any
	if needs != nil && values[0] != "null" {
		need = values[0]
	}
	changed, e := r.store.Writer.ExecContext(ctx, `UPDATE assistant_tasks SET state = ?,needs_you_json = CASE WHEN ? THEN ? ELSE needs_you_json END,result_json = COALESCE(?,result_json),thread_execution_id = COALESCE(?,thread_execution_id),finished_at = COALESCE(?,finished_at),updated_at = ? WHERE id = ? AND state NOT IN ('done','failed','cancelled')`, state, needs != nil, need, values[1], execution, finish, stamp, id)
	if e != nil {
		return Task{}, dbError("set assistant task state", e)
	}
	n, e := changed.RowsAffected()
	if e != nil {
		return Task{}, dbError("set assistant task state", e)
	}
	if n != 1 {
		return Task{}, core.Error{Kind: core.Conflict, Detail: "task already finished"}
	}
	return r.GetTaskAny(ctx, id)
}

func (r *Repo) DeleteThread(ctx context.Context, owner, id string) (Thread, []string, error) {
	t, e := r.GetThread(ctx, owner, id)
	if e != nil {
		return Thread{}, nil, e
	}
	paths := []string{}
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, "SELECT path FROM assistant_attachments WHERE thread_id = ? AND owner_user_id = ?", id, owner)
		if e != nil {
			return dbError("assistant thread attachments", e)
		}
		for rows.Next() {
			var path string
			if e = rows.Scan(text{value: &path}); e != nil {
				rows.Close()
				return dbError("assistant thread attachments", e)
			}
			paths = append(paths, path)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return dbError("assistant thread attachments", e)
		}
		_, e = tx.ExecContext(ctx, "DELETE FROM assistant_threads WHERE id = ? AND owner_user_id = ?", id, owner)
		return dbError("delete assistant thread", e)
	})
	return t, paths, dbError("delete assistant thread", e)
}
func (r *Repo) AttachmentPaths(ctx context.Context, owner string) ([]string, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT path FROM assistant_attachments WHERE owner_user_id = ?", owner)
	if e != nil {
		return nil, dbError("assistant attachment paths", e)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var path string
		if e = rows.Scan(text{value: &path}); e != nil {
			return nil, dbError("assistant attachment paths", e)
		}
		out = append(out, path)
	}
	return out, dbError("assistant attachment paths", rows.Err())
}
func (r *Repo) ExpiredIncognito(ctx context.Context, cutoff string) ([]Thread, error) {
	return r.threads(ctx, "expired incognito threads", "SELECT "+threadColumns+" FROM assistant_threads WHERE incognito = 1 AND COALESCE(last_turn_at,created_at) < ?", cutoff)
}
func (r *Repo) AddAttachment(ctx context.Context, owner, thread string, a Attachment) error {
	return r.exec(ctx, "add assistant attachment", `INSERT INTO assistant_attachments(id,thread_id,owner_user_id,name,path,mime,size,created_at) VALUES(?,?,?,?,?,?,?,?)`, a.ID, thread, owner, a.Name, a.Path, a.MIME, a.Size, now())
}
func (r *Repo) Attachments(ctx context.Context, owner, thread string, ids []string) ([]Attachment, error) {
	out := []Attachment{}
	for _, id := range ids[:min(len(ids), 20)] {
		var a Attachment
		e := r.store.Reader.QueryRowContext(ctx, "SELECT id,name,path,mime,size FROM assistant_attachments WHERE id = ? AND owner_user_id = ? AND thread_id = ?", id, owner, thread).Scan(text{value: &a.ID}, text{value: &a.Name}, text{value: &a.Path}, text{value: &a.MIME}, integer{value: &a.Size})
		if errors.Is(e, sql.ErrNoRows) {
			continue
		}
		if e != nil {
			return nil, dbError("assistant attachment", e)
		}
		out = append(out, a)
	}
	return out, nil
}
func (r *Repo) BindTaskExecution(ctx context.Context, id, execution string) error {
	return r.exec(ctx, "bind task execution", "UPDATE assistant_tasks SET thread_execution_id = ? WHERE id = ? AND state NOT IN ('done','failed','cancelled')", execution, id)
}
func (r *Repo) ClaimTask(ctx context.Context, id, from, to string) (bool, error) {
	changed, e := r.store.Writer.ExecContext(ctx, "UPDATE assistant_tasks SET state = ?,updated_at = ? WHERE id = ? AND state = ?", to, now(), id, from)
	if e != nil {
		return false, dbError("claim assistant task", e)
	}
	n, e := changed.RowsAffected()
	return n == 1, dbError("claim assistant task", e)
}
func (r *Repo) SetTaskAgentRun(ctx context.Context, id, agent, run string) error {
	return r.exec(ctx, "set assistant task run", "UPDATE assistant_tasks SET agent_id = ?,agent_run_id = ?,updated_at = ? WHERE id = ?", agent, run, now(), id)
}
func (r *Repo) DueReminders(ctx context.Context, stamp string) ([]Task, error) {
	return r.tasks(ctx, "due assistant reminders", "SELECT "+taskColumns+" FROM assistant_tasks WHERE kind = 'reminder' AND state IN ('queued','running') AND run_at IS NOT NULL AND run_at <= ? ORDER BY run_at LIMIT 100", stamp)
}
func (r *Repo) TasksWithPendingFollowup(ctx context.Context) ([]Task, error) {
	return r.tasks(ctx, "pending assistant followups", "SELECT "+taskColumns+" FROM assistant_tasks WHERE state = 'running' AND json_extract(result_json,'$.followup_pending') = 1 LIMIT 50")
}
func (r *Repo) RunningDelegations(ctx context.Context) ([]Task, error) {
	return r.tasks(ctx, "running assistant delegations", "SELECT "+taskColumns+" FROM assistant_tasks WHERE kind = 'delegation' AND state = 'running' AND agent_run_id IS NOT NULL LIMIT 200")
}
func (r *Repo) OpenApprovals(ctx context.Context) ([]Task, error) {
	return r.tasks(ctx, "open assistant approvals", "SELECT "+taskColumns+" FROM assistant_tasks WHERE kind = 'approval' AND state = 'needs_you' LIMIT 200")
}
func (r *Repo) Routing(ctx context.Context, owner string) (*RoutingRow, error) {
	var out RoutingRow
	var rules, limits, stamp string
	var failover, approval int64
	e := r.store.Reader.QueryRowContext(ctx, "SELECT rules_json,auto_failover,memory_approval,limits_json,updated_at FROM assistant_routing WHERE owner_user_id = ?", owner).Scan(text{value: &rules}, integer{value: &failover}, integer{value: &approval}, text{value: &limits}, text{value: &stamp})
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("assistant routing", e)
	}
	out.Rules = canonical([]byte(rules))
	if out.Rules == nil {
		out.Rules = json.RawMessage("null")
	}
	out.Limits = canonical([]byte(limits))
	if out.Limits == nil {
		out.Limits = json.RawMessage("null")
	}
	out.AutoFailover = failover != 0
	out.MemoryApproval = approval != 0
	out.UpdatedAt = &stamp
	return &out, nil
}
func (r *Repo) PutRouting(ctx context.Context, owner string, rules json.RawMessage, autoFailover, memoryApproval bool) error {
	if rules == nil {
		rules = json.RawMessage("null")
	}
	values, e := jsonValues(rules)
	if e != nil {
		return e
	}
	return r.exec(ctx, "put assistant routing", `INSERT INTO assistant_routing(owner_user_id,rules_json,auto_failover,memory_approval,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(owner_user_id) DO UPDATE SET rules_json=excluded.rules_json,auto_failover=excluded.auto_failover,memory_approval=excluded.memory_approval,updated_at=excluded.updated_at`, owner, values[0], autoFailover, memoryApproval, now())
}
func (r *Repo) SetLimits(ctx context.Context, owner string, limits json.RawMessage) error {
	if limits == nil {
		limits = json.RawMessage("null")
	}
	values, e := jsonValues(limits)
	if e != nil {
		return e
	}
	return r.exec(ctx, "set assistant limits", `INSERT INTO assistant_routing(owner_user_id,limits_json,updated_at) VALUES(?,?,?) ON CONFLICT(owner_user_id) DO UPDATE SET limits_json=excluded.limits_json`, owner, values[0], now())
}
func (r *Repo) AssistantPrincipal(ctx context.Context, owner string) (string, error) {
	if e := r.exec(ctx, "ensure assistant principal", `INSERT OR IGNORE INTO agent_principals(id,kind,owner_user_id,ref_id,name,created_at) VALUES(?,'assistant',?,'','Otto',?)`, core.NewID(), owner, now()); e != nil {
		return "", e
	}
	var id string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT id FROM agent_principals WHERE kind = 'assistant' AND owner_user_id = ? AND ref_id = ''", owner).Scan(text{value: &id})
	return id, dbError("assistant principal", e)
}
func (r *Repo) SetGrant(ctx context.Context, principal, kind, resource, mode string) error {
	return r.exec(ctx, "set agent grant", `INSERT INTO agent_grants(principal_id,resource_kind,resource,mode,created_at) VALUES(?,?,?,?,?) ON CONFLICT(principal_id,resource_kind,resource) DO UPDATE SET mode=excluded.mode`, principal, kind, resource, mode, now())
}
func (r *Repo) GrantMode(ctx context.Context, principal, kind, resource string) (*string, error) {
	var mode string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT mode FROM agent_grants WHERE principal_id = ? AND resource_kind = ? AND resource = ?", principal, kind, resource).Scan(text{value: &mode})
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return &mode, dbError("agent grant", e)
}
func (r *Repo) PersonalAgentsNamed(ctx context.Context, name string) ([]AgentMatch, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT id,workspace_id FROM personal_agents WHERE lower(name) = lower(?) LIMIT 20", strings.TrimSpace(name))
	if e != nil {
		return nil, dbError("personal agents by name", e)
	}
	defer rows.Close()
	out := []AgentMatch{}
	for rows.Next() {
		var match AgentMatch
		if e = rows.Scan(text{value: &match.AgentID}, text{value: &match.WorkspaceID}); e != nil {
			return nil, dbError("personal agents by name", e)
		}
		out = append(out, match)
	}
	return out, dbError("personal agents by name", rows.Err())
}
