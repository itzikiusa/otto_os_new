package personalagentsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"unicode/utf8"
)

type Repo struct{ store *state.Store }

func New(s *state.Store) *Repo      { return &Repo{store: s} }
func (r *Repo) Store() *state.Store { return r.store }
func stamp() string                 { return chronotime.Now().RFC3339() }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func compact(raw json.RawMessage) (string, error) {
	if raw == nil {
		return "null", nil
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "json: " + e.Error()}
	}
	b, e := orderedjson.Marshal(v)
	return string(b), e
}
func valueOrNull(raw string) json.RawMessage {
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		return json.RawMessage("null")
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return json.RawMessage("null")
	}
	return b
}

type scanner interface{ Scan(...any) error }
type text struct {
	value    *string
	optional **string
}

func (t text) Scan(v any) error {
	if v == nil && t.optional != nil {
		*t.optional = nil
		return nil
	}
	s, ok := v.(string)
	if !ok || !utf8.ValidString(s) {
		return fmt.Errorf("invalid SQLite String %T", v)
	}
	if t.optional != nil {
		*t.optional = &s
	} else {
		*t.value = s
	}
	return nil
}

type integer struct{ value *int64 }

func (i integer) Scan(v any) error {
	n, ok := v.(int64)
	if !ok {
		return fmt.Errorf("invalid SQLite i64 %T", v)
	}
	*i.value = n
	return nil
}
func txt(s *string) text  { return text{value: s} }
func opt(s **string) text { return text{optional: s} }

const agentColumns = `admission_generation,id,workspace_id,name,avatar,soul_md,provider,model,cwd,browser,delivery_json,enabled,chat_session_id,created_by,created_at,updated_at`

func scanAgent(row scanner) (PersonalAgent, error) { return scanAgentWith(row) }
func scanAgentWith(row scanner, extra ...any) (PersonalAgent, error) {
	var a PersonalAgent
	var browser, enabled int64
	var delivery string
	fields := []any{integer{&a.AdmissionGeneration}, txt(&a.ID), txt(&a.WorkspaceID), txt(&a.Name), txt(&a.Avatar), txt(&a.SoulMD), txt(&a.Provider), txt(&a.Model), txt(&a.CWD), integer{&browser}, txt(&delivery), integer{&enabled}, opt(&a.ChatSessionID), opt(&a.CreatedBy), txt(&a.CreatedAt), txt(&a.UpdatedAt)}
	e := row.Scan(append(fields, extra...)...)
	if e != nil {
		return a, e
	}
	a.Browser = browser != 0
	a.Enabled = enabled != 0
	a.Delivery = valueOrNull(delivery)
	return a, nil
}
func (r *Repo) Create(ctx context.Context, a NewPersonalAgent) (PersonalAgent, error) {
	id, now := core.NewID(), stamp()
	delivery, e := compact(a.Delivery)
	if e != nil {
		return PersonalAgent{}, e
	}
	_, e = r.store.Writer.ExecContext(ctx, `INSERT INTO personal_agents(id,workspace_id,name,avatar,soul_md,provider,model,cwd,browser,delivery_json,enabled,created_by,created_at,updated_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, a.WorkspaceID, a.Name, a.Avatar, a.SoulMD, a.Provider, a.Model, a.CWD, a.Browser, delivery, a.Enabled, a.CreatedBy, now, now)
	if e != nil {
		return PersonalAgent{}, dbError("create personal agent", e)
	}
	return r.Get(ctx, id)
}
func (r *Repo) Get(ctx context.Context, id string) (PersonalAgent, error) {
	a, e := scanAgent(r.store.Reader.QueryRowContext(ctx, "SELECT "+agentColumns+" FROM personal_agents WHERE id=?", id))
	return a, dbError("personal agent not found", e)
}
func (r *Repo) ListByWorkspace(ctx context.Context, ws string) ([]PersonalAgent, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+agentColumns+" FROM personal_agents WHERE workspace_id=? ORDER BY created_at ASC", ws)
	if e != nil {
		return nil, dbError("list personal agents", e)
	}
	defer rows.Close()
	out := []PersonalAgent{}
	for rows.Next() {
		a, e := scanAgent(rows)
		if e != nil {
			return nil, dbError("list personal agents", e)
		}
		out = append(out, a)
	}
	return out, dbError("list personal agents", rows.Err())
}
func (r *Repo) Update(ctx context.Context, id string, p PersonalAgentPatch) (PersonalAgent, error) {
	var delivery *string
	if p.Delivery != nil {
		s, e := compact(*p.Delivery)
		if e != nil {
			return PersonalAgent{}, e
		}
		delivery = &s
	}
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agents SET name=COALESCE(?,name),avatar=COALESCE(?,avatar),soul_md=COALESCE(?,soul_md),provider=COALESCE(?,provider),model=COALESCE(?,model),cwd=COALESCE(?,cwd),browser=COALESCE(?,browser),delivery_json=COALESCE(?,delivery_json),enabled=COALESCE(?,enabled),updated_at=? WHERE id=?`, p.Name, p.Avatar, p.SoulMD, p.Provider, p.Model, p.CWD, p.Browser, delivery, p.Enabled, stamp(), id)
	if e != nil {
		return PersonalAgent{}, dbError("update personal agent", e)
	}
	return r.Get(ctx, id)
}
func (r *Repo) Delete(ctx context.Context, id string) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM personal_agents WHERE id=?`, id)
	if e == nil {
		invalidateAutonomy(r.store, id)
	}
	return dbError("delete personal agent", e)
}
func (r *Repo) SetChatSession(ctx context.Context, id string, sessionID *string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE personal_agents SET chat_session_id=?,updated_at=? WHERE id=?`, sessionID, stamp(), id)
	return dbError("set personal agent chat session", e)
}
func (r *Repo) Context(ctx context.Context, id string) (string, string, error) {
	var content, version string
	e := r.store.Reader.QueryRowContext(ctx, `SELECT content,version FROM personal_agent_context WHERE agent_id=?`, id).Scan(txt(&content), txt(&version))
	if errors.Is(e, sql.ErrNoRows) {
		return "", "missing", nil
	}
	return content, version, dbError("get agent context", e)
}
func (r *Repo) SaveContext(ctx context.Context, id, expected, content string) (string, error) {
	if len(content) > 1024*1024 {
		return "", core.Error{Kind: core.Invalid, Detail: "agent context exceeds 1 MiB"}
	}
	v := core.NewID()
	result, e := r.store.Writer.ExecContext(ctx, `INSERT INTO personal_agent_context(agent_id,content,version,updated_at) SELECT ?,?,?,? WHERE ?='missing' OR EXISTS(SELECT 1 FROM personal_agent_context WHERE agent_id=? AND version=?) ON CONFLICT(agent_id) DO UPDATE SET content=excluded.content,version=excluded.version,updated_at=excluded.updated_at WHERE personal_agent_context.version=?`, id, content, v, stamp(), expected, id, expected, expected)
	if e != nil {
		return "", dbError("save agent context", e)
	}
	n, e := result.RowsAffected()
	if e != nil {
		return "", dbError("save agent context", e)
	}
	if n == 0 {
		return "", core.Error{Kind: core.Conflict, Detail: "Context changed since you opened it. Reload and reconcile your edits."}
	}
	return v, nil
}
