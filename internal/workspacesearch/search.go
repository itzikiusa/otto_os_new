// Package workspacesearch ports the command palette's bounded metadata fan-out.
// Every source is authorized before data is touched; no provider or network is used.
package workspacesearch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/memory"
	"otto/internal/state"
	"otto/internal/vault"
	"sort"
	"strings"
)

const Cap = 5

type Hit struct {
	Kind     string   `json:"kind"`
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Subtitle *string  `json:"subtitle"`
	Actions  []string `json:"actions"`
}
type scored struct {
	score   int
	updated string
	hit     Hit
}
type projection struct {
	kind    string
	feature access.Feature
	sql     string
	actions []string
}

var projections = []projection{
	{"story", access.Product, `SELECT id,title,source_key AS secondary,source_key AS subtitle,updated_at FROM product_stories WHERE ?1 IS NOT NULL ORDER BY created_at DESC`, []string{"open", "send-to-agent", "copy-context"}},
	{"workflow", access.Workflows, `SELECT id,name AS title,description AS secondary,NULLIF(description,'') AS subtitle,updated_at FROM workflows WHERE workspace_id=?1 ORDER BY updated_at DESC`, []string{"open", "rerun"}},
	{"api_request", access.ApiClient, `SELECT id,name AS title,method||' '||url AS secondary,method||' '||url AS subtitle,updated_at FROM api_requests WHERE workspace_id=?1 ORDER BY position,name`, []string{"open", "rerun", "send-to-agent"}},
	{"swarm_project", access.Swarm, `SELECT p.id,p.name AS title,p.description AS secondary,s.name AS subtitle,p.updated_at FROM swarm_projects p JOIN swarms s ON s.id=p.swarm_id WHERE s.workspace_id=?1 ORDER BY s.created_at DESC,p.order_idx,p.created_at`, []string{"open", "send-to-agent"}},
	{"swarm_task", access.Swarm, `SELECT t.id,t.title,t.description AS secondary,s.name||' · '||t.status AS subtitle,t.updated_at FROM swarm_tasks t JOIN swarms s ON s.id=t.swarm_id WHERE s.workspace_id=?1 ORDER BY s.created_at DESC,t.order_idx,t.created_at`, []string{"open", "send-to-agent", "copy-context"}},
	{"repo", access.Git, `SELECT id,name AS title,remote_url AS secondary,remote_url AS subtitle,created_at AS updated_at FROM repos WHERE workspace_id=?1 ORDER BY name`, []string{"open", "review"}},
	{"broker_cluster", access.Database, `SELECT id,name AS title,bootstrap_servers AS secondary,bootstrap_servers AS subtitle,created_at AS updated_at FROM broker_clusters WHERE workspace_id=?1 OR workspace_id IS NULL ORDER BY name`, []string{"open", "send-to-agent"}},
	{"canvas", access.Canvas, `SELECT id,title,section AS secondary,section AS subtitle,updated_at FROM canvas_scenes WHERE workspace_id=?1 ORDER BY updated_at DESC`, []string{"Open in Canvas"}},
}

type Service struct {
	store  *state.Store
	vault  *vault.Engine
	memory *memory.Service
	grants *access.GrantsRepo
	roles  *access.RoleChecker
}

func New(store *state.Store, v *vault.Engine, m *memory.Service) (*Service, error) {
	if store == nil || store.Reader == nil || v == nil || v.Store() == nil || v.Store().Pool() != store || m == nil || !m.UsesStore(store) {
		return nil, errors.New("workspace search requires actual shared state, Vault and local memory repository")
	}
	return &Service{store, v, m, access.NewGrantsRepo(store), access.NewRoleChecker(store)}, nil
}
func lower(s string) string { return cases.Lower(language.Und).String(s) }
func metadata(ctx context.Context, store *state.Store, p projection, ws, query string, limit int) ([]scored, error) {
	limit = min(limit, 100)
	out := make([]scored, 0, max(limit, 0))
	if limit <= 0 {
		return out, nil
	}
	q := lower(query)
	rows, e := store.Reader.QueryContext(ctx, p.sql, ws)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, updated string
		var secondary, subtitle sql.NullString
		if e = rows.Scan(&id, &title, &secondary, &subtitle, &updated); e != nil {
			return nil, e
		}
		score := 1
		if strings.Contains(lower(title), q) {
			score = 2
		} else if !strings.Contains(lower(secondary.String), q) {
			continue
		}
		var sub *string
		if subtitle.Valid {
			v := subtitle.String
			sub = &v
		}
		out = append(out, scored{score, updated, Hit{p.kind, id, title, sub, append([]string{}, p.actions...)}})
		if len(out) == limit {
			break
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
func (s *Service) Search(ctx context.Context, user identity.User, workspace, query string) ([]Hit, error) {
	if e := s.roles.Check(ctx, user, workspace, auth.Viewer); e != nil {
		return nil, e
	}
	q := lower(strings.TrimSpace(query))
	out := []Hit{}
	if len(q) < 2 {
		return out, nil
	}
	grants := []access.Grant{}
	var e error
	if !user.IsRoot {
		grants, e = s.grants.GrantsFor(ctx, user.ID)
		if e != nil {
			return nil, e
		}
	}
	can := func(f access.Feature) bool {
		if user.IsRoot {
			return true
		}
		for _, g := range grants {
			if g.Feature == f && g.Capability >= access.View {
				return true
			}
		}
		return false
	}
	all := []scored{}
	for _, p := range projections {
		if !can(p.feature) {
			continue
		}
		if rows, e := metadata(ctx, s.store, p, workspace, q, Cap); e == nil {
			all = append(all, rows...)
		}
	}
	if can(access.Product) {
		var viewer *string
		if !user.IsRoot {
			viewer = &user.ID
		}
		if rows, e := s.memory.SearchKeywordRows(ctx, workspace, q, viewer, Cap); e == nil {
			for _, m := range rows {
				score := 1
				if strings.Contains(lower(m.Title), q) {
					score = 2
				}
				subtitle := m.Collection + " / " + m.Kind
				all = append(all, scored{score, m.CreatedAt, Hit{"memory", m.ID, m.Title, &subtitle, []string{"open", "copy-context"}}})
			}
		}
		if vaults, e := s.vault.List(ctx, workspace); e == nil {
			remaining := Cap
			for _, v := range vaults {
				if remaining == 0 {
					break
				}
				if hits, e := s.vault.Search(ctx, workspace, v.ID, vault.SearchReq{Query: q, Limit: uint64(remaining)}); e == nil {
					for _, h := range hits[:min(len(hits), remaining)] {
						remaining--
						score := 1
						if strings.Contains(lower(h.Title), q) {
							score = 2
						}
						path := h.Path
						all = append(all, scored{score, "", Hit{"vault_note", fmt.Sprintf("%d:%s", v.ID, h.Path), h.Title, &path, []string{"open"}}})
					}
				}
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score > all[j].score
		}
		return all[i].updated > all[j].updated
	})
	for _, r := range all {
		out = append(out, r.hit)
	}
	return out, nil
}
