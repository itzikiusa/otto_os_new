package personalagentsrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
	"sync"
	"weak"
)

type autonomyKey struct {
	pool weak.Pointer[state.Store]
	id   string
}

var autonomyCache = struct {
	sync.Mutex
	generation uint64
	values     map[autonomyKey]AgentAutonomy
}{values: map[autonomyKey]AgentAutonomy{}}

func cloneAutonomy(v AgentAutonomy) AgentAutonomy {
	v.Goals = append([]StandingGoal{}, v.Goals...)
	for i := range v.Goals {
		if p := v.Goals[i].LastRunAt; p != nil {
			s := *p
			v.Goals[i].LastRunAt = &s
		}
	}
	v.Rules = append([]AgentRule{}, v.Rules...)
	for i := range v.Rules {
		if p := v.Rules[i].Enforce; p != nil {
			x := *p
			x.Terms = append([]string{}, x.Terms...)
			v.Rules[i].Enforce = &x
		}
	}
	return v
}
func invalidateAutonomy(s *state.Store, id string) {
	autonomyCache.Lock()
	defer autonomyCache.Unlock()
	autonomyCache.generation++
	delete(autonomyCache.values, autonomyKey{weak.Make(s), id})
}
func parseAutonomy(raw string) AgentAutonomy {
	v := DefaultAgentAutonomy()
	if v.UnmarshalJSON([]byte(raw)) != nil {
		return DefaultAgentAutonomy()
	}
	return v
}
func (r *Repo) Autonomy(ctx context.Context, id string) (AgentAutonomy, error) {
	key := autonomyKey{weak.Make(r.store), id}
	autonomyCache.Lock()
	generation := autonomyCache.generation
	v, ok := autonomyCache.values[key]
	autonomyCache.Unlock()
	if ok {
		return cloneAutonomy(v), nil
	}
	var raw string
	e := r.store.Reader.QueryRowContext(ctx, `SELECT config_json FROM personal_agent_autonomy WHERE agent_id=?`, id).Scan(txt(&raw))
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return AgentAutonomy{}, dbError("get agent autonomy", e)
	}
	v = parseAutonomy(raw)
	autonomyCache.Lock()
	if generation == autonomyCache.generation {
		if len(autonomyCache.values) >= 512 {
			if _, ok := autonomyCache.values[key]; !ok {
				clear(autonomyCache.values)
			}
		}
		autonomyCache.values[key] = cloneAutonomy(v)
	}
	autonomyCache.Unlock()
	return v, nil
}
func autonomyJSON(cfg AgentAutonomy) (string, error) {
	b, e := sourceJSON(cfg)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "autonomy json: " + e.Error()}
	}
	return string(b), nil
}
func (r *Repo) SaveAutonomy(ctx context.Context, id string, cfg AgentAutonomy) error {
	body, e := autonomyJSON(cfg)
	if e != nil {
		return e
	}
	_, e = r.store.Writer.ExecContext(ctx, `INSERT INTO personal_agent_autonomy(agent_id,config_json,updated_at)VALUES(?,?,?) ON CONFLICT(agent_id) DO UPDATE SET config_json=excluded.config_json,updated_at=excluded.updated_at`, id, body, stamp())
	if e != nil {
		return dbError("save agent autonomy", e)
	}
	invalidateAutonomy(r.store, id)
	return nil
}
func (r *Repo) ListProactive(ctx context.Context) ([]ProactiveAgent, error) {
	cols := "a." + strings.ReplaceAll(agentColumns, ",", ",a.")
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT `+cols+`,x.config_json FROM personal_agents a JOIN personal_agent_autonomy x ON x.agent_id=a.id JOIN workspaces w ON w.id=a.workspace_id WHERE a.enabled=1 AND w.archived=0 AND json_valid(x.config_json) AND json_extract(x.config_json,'$.proactive.enabled')=1`)
	if e != nil {
		return nil, dbError("list proactive personal agents", e)
	}
	defer rows.Close()
	out := []ProactiveAgent{}
	for rows.Next() {
		var raw string
		a, e := scanAgentWith(rows, txt(&raw))
		if e != nil {
			return nil, dbError("list proactive personal agents", e)
		}
		out = append(out, ProactiveAgent{Agent: a, Autonomy: parseAutonomy(raw)})
	}
	return out, dbError("list proactive personal agents", rows.Err())
}

type WorkspaceAgentDetail struct {
	Agent     PersonalAgent
	Autonomy  AgentAutonomy
	Schedules []PersonalAgentSchedule
}

// ListWorkspaceDetails loads every agent in ws with its autonomy config and
// schedules using two set reads inside one read-only snapshot transaction
// (matching Rust list_workspace_details without N+1 queries or schema changes).
func (r *Repo) ListWorkspaceDetails(ctx context.Context, ws string) ([]WorkspaceAgentDetail, error) {
	tx, e := r.store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, dbError("begin agent details read", e)
	}
	defer func() { _ = tx.Rollback() }()

	acols := "a." + strings.ReplaceAll(agentColumns, ",", ",a.")
	rows, e := tx.QueryContext(ctx, `SELECT `+acols+`,x.config_json FROM personal_agents a LEFT JOIN personal_agent_autonomy x ON x.agent_id=a.id WHERE a.workspace_id=? ORDER BY a.created_at ASC,a.id ASC`, ws)
	if e != nil {
		return nil, dbError("list agents and autonomy", e)
	}
	out := []WorkspaceAgentDetail{}
	idx := map[string]int{}
	for rows.Next() {
		var raw *string
		a, e := scanAgentWith(rows, opt(&raw))
		if e != nil {
			rows.Close()
			return nil, dbError("list agents and autonomy", e)
		}
		cfg := DefaultAgentAutonomy()
		if raw != nil {
			cfg = parseAutonomy(*raw)
		}
		idx[a.ID] = len(out)
		out = append(out, WorkspaceAgentDetail{Agent: a, Autonomy: cfg, Schedules: []PersonalAgentSchedule{}})
	}
	if e := rows.Err(); e != nil {
		rows.Close()
		return nil, dbError("list agents and autonomy", e)
	}
	rows.Close()

	if len(out) > 0 {
		scols := "s." + strings.ReplaceAll(scheduleColumns, ",", ",s.")
		srows, e := tx.QueryContext(ctx, `SELECT `+scols+` FROM personal_agent_schedules s JOIN personal_agents a ON a.id=s.agent_id WHERE a.workspace_id=? ORDER BY s.created_at ASC,s.id ASC`, ws)
		if e != nil {
			return nil, dbError("list workspace routines", e)
		}
		for srows.Next() {
			s, e := scanSchedule(srows)
			if e != nil {
				srows.Close()
				return nil, dbError("list workspace routines", e)
			}
			if i, ok := idx[s.AgentID]; ok {
				out[i].Schedules = append(out[i].Schedules, s)
			}
		}
		if e := srows.Err(); e != nil {
			srows.Close()
			return nil, dbError("list workspace routines", e)
		}
		srows.Close()
	}
	if e := tx.Commit(); e != nil {
		return nil, dbError("end agent details read", e)
	}
	return out, nil
}
