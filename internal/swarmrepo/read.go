package swarmrepo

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
)

type Repository struct{ store *state.Store }

func New(s *state.Store) *Repository { return &Repository{s} }
func (r *Repository) UsesStore(s *state.Store) bool {
	return r != nil && s != nil && r.store == s && s.Reader != nil && s.Writer != nil
}
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func timestamp(raw string) (chronotime.Time, error) {
	t, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return t, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", raw, e)}
	}
	return t, nil
}
func jsonColumn(raw string) (json.RawMessage, error) {
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	return b, nil
}

const swarmColumns = `id,workspace_id,name,description,preset_slug,status,config_json,max_total_runs,max_cost_usd,max_runtime_secs,max_attempts,run_started_at,pause_reason,created_by,created_at,updated_at`
const projectColumns = `id,swarm_id,workspace_id,name,description,repo_path,goal_md,story_id,skills_json,integration_branch,origin_channel,origin_chat,origin_thread,status,order_idx,created_by,created_at,updated_at`

type scanner interface{ Scan(...any) error }

func scanSwarm(row scanner) (Swarm, error) {
	var s Swarm
	var config, created, updated string
	var started *string
	e := row.Scan(&s.ID, &s.WorkspaceID, &s.Name, &s.Description, &s.PresetSlug, &s.Status, &config, &s.MaxTotalRuns, &s.MaxCostUSD, &s.MaxRuntimeSecs, &s.MaxAttempts, &started, &s.PauseReason, &s.CreatedBy, &created, &updated)
	if e != nil {
		return s, e
	}
	s.Config, e = jsonColumn(config)
	if e != nil {
		return s, e
	}
	if started != nil {
		t, err := timestamp(*started)
		if err != nil {
			return s, err
		}
		s.RunStartedAt = &t
	}
	s.CreatedAt, e = timestamp(created)
	if e != nil {
		return s, e
	}
	s.UpdatedAt, e = timestamp(updated)
	return s, e
}
func scanProject(row scanner) (SwarmProject, error) {
	var s SwarmProject
	var skills, created, updated string
	e := row.Scan(&s.ID, &s.SwarmID, &s.WorkspaceID, &s.Name, &s.Description, &s.RepoPath, &s.GoalMD, &s.StoryID, &skills, &s.IntegrationBranch, &s.OriginChannel, &s.OriginChat, &s.OriginThread, &s.Status, &s.OrderIdx, &s.CreatedBy, &created, &updated)
	if e != nil {
		return s, e
	}
	s.Skills, e = jsonColumn(skills)
	if e != nil {
		return s, e
	}
	s.CreatedAt, e = timestamp(created)
	if e != nil {
		return s, e
	}
	s.UpdatedAt, e = timestamp(updated)
	return s, e
}

// Scan errors retain source conversion errors without inventing a second DB label.
func convertedError(label string, e error) error {
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	return dbError(label, e)
}
func (r *Repository) ListSwarms(ctx context.Context, ws string) ([]Swarm, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+swarmColumns+" FROM swarms WHERE workspace_id=? ORDER BY created_at DESC", ws)
	if e != nil {
		return nil, dbError("list swarms", e)
	}
	defer rows.Close()
	out := []Swarm{}
	for rows.Next() {
		v, e := scanSwarm(rows)
		if e != nil {
			return nil, convertedError("list swarms", e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list swarms", e)
	}
	return out, nil
}
func (r *Repository) GetSwarm(ctx context.Context, id string) (Swarm, error) {
	v, e := scanSwarm(r.store.Reader.QueryRowContext(ctx, "SELECT "+swarmColumns+" FROM swarms WHERE id=?", id))
	if e != nil {
		return v, convertedError("get swarm", e)
	}
	return v, nil
}
func (r *Repository) ListProjects(ctx context.Context, id string) ([]SwarmProject, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+projectColumns+" FROM swarm_projects WHERE swarm_id=? ORDER BY order_idx,created_at", id)
	if e != nil {
		return nil, dbError("list projects", e)
	}
	defer rows.Close()
	out := []SwarmProject{}
	for rows.Next() {
		v, e := scanProject(rows)
		if e != nil {
			return nil, convertedError("list projects", e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list projects", e)
	}
	return out, nil
}
func (r *Repository) GetProject(ctx context.Context, id string) (SwarmProject, error) {
	v, e := scanProject(r.store.Reader.QueryRowContext(ctx, "SELECT "+projectColumns+" FROM swarm_projects WHERE id=? AND swarm_id IS NOT NULL", id))
	if e != nil {
		return v, convertedError("get project", e)
	}
	return v, nil
}
