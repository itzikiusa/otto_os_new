// Package mission assembles the source six-bucket queue from the shared owners.
// It is distinct from the workgraph projection and never mutates its sources.
package mission

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/keyedlocks"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/usage/budget"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Item struct {
	Kind      string   `json:"kind"`
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Status    string   `json:"status"`
	SessionID *string  `json:"session_id,omitempty"`
	Repo      *string  `json:"repo,omitempty"`
	CostUSD   *float64 `json:"cost_usd,omitempty"`
	AgeSecs   int64    `json:"age_secs"`
}

func (v Item) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("kind", v.Kind)
	o.Set("id", v.ID)
	o.Set("title", v.Title)
	o.Set("status", v.Status)
	if v.SessionID != nil {
		o.Set("session_id", *v.SessionID)
	}
	if v.Repo != nil {
		o.Set("repo", *v.Repo)
	}
	if v.CostUSD != nil {
		o.Set("cost_usd", *v.CostUSD)
	}
	o.Set("age_secs", v.AgeSecs)
	return orderedjson.Marshal(o)
}

type View struct {
	NeedsYou    []Item `json:"needs_you"`
	Working     []Item `json:"working"`
	ReviewReady []Item `json:"review_ready"`
	Waiting     []Item `json:"waiting"`
	Failed      []Item `json:"failed"`
	BudgetWarn  []Item `json:"budget_warn"`
}

func empty() View { return View{[]Item{}, []Item{}, []Item{}, []Item{}, []Item{}, []Item{}} }
func cloneItems(v []Item) []Item {
	o := make([]Item, len(v))
	for i, x := range v {
		o[i] = x
		if x.SessionID != nil {
			z := *x.SessionID
			o[i].SessionID = &z
		}
		if x.Repo != nil {
			z := *x.Repo
			o[i].Repo = &z
		}
		if x.CostUSD != nil {
			z := *x.CostUSD
			o[i].CostUSD = &z
		}
	}
	return o
}
func (v View) clone() View {
	return View{cloneItems(v.NeedsYou), cloneItems(v.Working), cloneItems(v.ReviewReady), cloneItems(v.Waiting), cloneItems(v.Failed), cloneItems(v.BudgetWarn)}
}

type cacheEntry struct {
	view View
	born time.Time
}
type Service struct {
	store    *state.Store
	manager  *sessionmanager.Manager
	budgets  *budget.Service
	mu       sync.Mutex
	cache    map[string]cacheEntry
	building *keyedlocks.Locks[string]
}

func New(s *state.Store, m *sessionmanager.Manager, b *budget.Service) (*Service, error) {
	if s == nil || s.Reader == nil || s.Writer == nil || m == nil || !m.UsesStore(s) || b == nil || !b.UsesStore(s) {
		return nil, errors.New("mission requires actual shared state, session manager and budget service")
	}
	return &Service{store: s, manager: m, budgets: b, cache: map[string]cacheEntry{}, building: keyedlocks.New[string]()}, nil
}
func (s *Service) UsesStore(v *state.Store) bool { return s != nil && v != nil && s.store == v }
func (s *Service) cached(ws string) (View, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.cache[ws]
	if ok && time.Since(v.born) < 3*time.Second {
		return v.view.clone(), true
	}
	return View{}, false
}
func (s *Service) singleFlight(ctx context.Context, ws string, build func() View) (View, error) {
	if v, ok := s.cached(ws); ok {
		return v, nil
	}
	g, e := s.building.Lock(ctx, ws)
	if e != nil {
		return View{}, e
	}
	defer g.Close()
	if v, ok := s.cached(ws); ok {
		return v, nil
	}
	v := build()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, x := range s.cache {
		if time.Since(x.born) >= 3*time.Second {
			delete(s.cache, k)
		}
	}
	s.cache[ws] = cacheEntry{v.clone(), time.Now()}
	return v, nil
}
func (s *Service) View(ctx context.Context, ws string) (View, error) {
	return s.singleFlight(ctx, ws, func() View { return s.build(ctx, ws) })
}
func age(now, then chronotime.Time) int64 {
	n := now.Sub(then).NumSeconds()
	if n < 0 {
		return 0
	}
	return n
}
func parsed(raw string, fallback chronotime.Time) chronotime.Time {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return fallback
	}
	return v
}
func sessionItem(v sessionmodel.Session, status string) Item {
	id := v.ID
	return Item{Kind: "session", ID: id, Title: v.Title, Status: status, SessionID: &id, AgeSecs: age(chronotime.Now(), v.LastActiveAt)}
}
func (s *Service) build(ctx context.Context, ws string) View {
	v := empty()
	now := chronotime.Now()
	archived := false
	kind := "agent"
	sessions, _ := s.manager.ListFiltered(ctx, []sessionsrepo.Scope{{WorkspaceID: ws}}, sessionsrepo.ListFilter{Archived: &archived, Kind: &kind})
	for _, x := range sessions {
		if x.Archived || x.Kind != sessionmodel.Agent {
			continue
		}
		switch x.Status {
		case sessionmodel.Working, sessionmodel.Running:
			v.Working = append(v.Working, sessionItem(x, "working"))
		case sessionmodel.Idle:
			v.Waiting = append(v.Waiting, sessionItem(x, "idle"))
			if a := age(now, x.LastActiveAt); a > 300 && x.Provider != "shell" {
				i := sessionItem(x, "needs_you")
				i.AgeSecs = a
				v.NeedsYou = append(v.NeedsYou, i)
			}
		}
	}
	s.reviews(ctx, ws, now, &v)
	rows, e := s.store.Reader.QueryContext(ctx, `SELECT r.id,r.started_at,w.name FROM workflow_runs r JOIN workflows w ON w.id=r.workflow_id WHERE r.workspace_id=? AND r.status='error' ORDER BY r.started_at DESC LIMIT 20`, ws)
	if e == nil {
		items := []Item{}
		valid := true
		for rows.Next() {
			var id, started, name string
			if rows.Scan(&id, &started, &name) != nil {
				valid = false
				break
			}
			items = append(items, Item{Kind: "workflow_run", ID: id, Title: name + " run failed", Status: "error", AgeSecs: age(now, parsed(started, now))})
		}
		if rows.Err() != nil {
			valid = false
		}
		rows.Close()
		if valid {
			v.Failed = append(v.Failed, items...)
		}
	}
	rows, e = s.store.Reader.QueryContext(ctx, `SELECT id,session_id,error,cost_usd,started_at,enqueued_at FROM swarm_runs WHERE workspace_id=? AND status='error' ORDER BY enqueued_at DESC LIMIT 20`, ws)
	if e == nil {
		items := []Item{}
		valid := true
		for rows.Next() {
			var id, enqueued string
			var session, detail, started sql.NullString
			var cost sql.NullFloat64
			if rows.Scan(&id, &session, &detail, &cost, &started, &enqueued) != nil {
				valid = false
				break
			}
			i := Item{Kind: "swarm_run", ID: id, Title: "Swarm run failed", Status: "error", AgeSecs: age(now, parsed(enqueued, now))}
			if started.Valid {
				i.AgeSecs = age(now, parsed(started.String, parsed(enqueued, now)))
			}
			if session.Valid {
				z := session.String
				i.SessionID = &z
			}
			if cost.Valid {
				z := cost.Float64
				i.CostUSD = &z
			}
			if detail.Valid {
				n := min(len(detail.String), 80)
				for !utf8.ValidString(detail.String[:n]) {
					n--
				}
				i.Title = "Swarm run failed: " + detail.String[:n]
			}
			items = append(items, i)
		}
		if rows.Err() != nil {
			valid = false
		}
		rows.Close()
		if valid {
			v.Failed = append(v.Failed, items...)
		}
	}
	if cfg := s.budgets.StoredConfig(ctx); cfg != nil {
		for _, row := range s.budgets.Status(ctx, *cfg).Rows {
			if !row.Warning && !row.Exceeded {
				continue
			}
			label := row.Key
			if row.Label != nil {
				label = *row.Label
			}
			status := "warning"
			if row.Exceeded {
				status = "exceeded"
			}
			spent := row.SpentUSD
			v.BudgetWarn = append(v.BudgetWarn, Item{Kind: "budget", ID: row.Key, Title: fmt.Sprintf("%s budget: $%s / $%s", label, fixedUSD(row.SpentUSD), fixedUSD(row.LimitUSD)), Status: status, CostUSD: &spent})
		}
	}
	return v
}
func (s *Service) reviews(ctx context.Context, ws string, now chronotime.Time, v *View) {
	rows, e := s.store.Reader.QueryContext(ctx, `SELECT r.id,r.pr_number,r.status,r.created_at,r.agents_json,gr.name FROM pr_reviews r JOIN repos gr ON gr.id=r.repo_id WHERE gr.workspace_id=? AND r.status IN ('running','done') ORDER BY r.created_at DESC LIMIT 20`, ws)
	if e != nil {
		return
	}
	type review struct {
		id, status, created string
		number              int64
		repo                *string
	}
	all := []review{}
	args := []any{}
	for rows.Next() {
		var x review
		var ignored string
		if rows.Scan(&x.id, &x.number, &x.status, &x.created, &ignored, &x.repo) != nil {
			rows.Close()
			return
		}
		all = append(all, x)
		if x.status != "running" {
			args = append(args, x.id)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return
	}
	drafts := map[string]int64{}
	if len(args) > 0 {
		q := `SELECT review_id,COUNT(*) FROM pr_review_comments WHERE state='draft' AND posted=0 AND review_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + `) GROUP BY review_id`
		r, e := s.store.Reader.QueryContext(ctx, q, args...)
		if e == nil {
			valid := true
			for r.Next() {
				var id string
				var n int64
				if r.Scan(&id, &n) != nil {
					valid = false
					break
				}
				drafts[id] = n
			}
			if r.Err() != nil {
				valid = false
			}
			r.Close()
			if !valid {
				drafts = map[string]int64{}
			}
		}
	}
	for _, x := range all {
		title := fmt.Sprintf("PR #%d review", x.number)
		if x.status != "running" {
			n := drafts[x.id]
			if n <= 0 {
				continue
			}
			suffix := ""
			if n != 1 {
				suffix = "s"
			}
			title = fmt.Sprintf("PR #%d — %d draft comment%s", x.number, n, suffix)
		}
		v.ReviewReady = append(v.ReviewReady, Item{Kind: "review", ID: x.id, Title: title, Status: x.status, Repo: x.repo, AgeSecs: age(now, parsed(x.created, now))})
	}
}

func fixedUSD(f float64) string {
	if math.IsInf(f, 1) {
		return "inf"
	}
	if math.IsInf(f, -1) {
		return "-inf"
	}
	if math.IsNaN(f) {
		return "NaN"
	}
	return fmt.Sprintf("%.2f", f)
}
