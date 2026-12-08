package usagehttp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/sessionsrepo"
	"otto/internal/usage"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
	"strings"
	"sync"
	"time"
)

func (h *handler) allSessions(ctx context.Context) []sessionsrepo.UsageLabelRow {
	h.mu.Lock()
	if time.Since(h.labelsAt) < 5*time.Second {
		v := append([]sessionsrepo.UsageLabelRow{}, h.labels...)
		h.mu.Unlock()
		return v
	}
	h.mu.Unlock()
	rows, e := h.o.Sessions.ListUsageLabels(ctx)
	if e != nil {
		slog.Warn("usage: could not list sessions for enrichment", "error", e)
		return []sessionsrepo.UsageLabelRow{}
	}
	h.mu.Lock()
	h.labels = append([]sessionsrepo.UsageLabelRow{}, rows...)
	h.labelsAt = time.Now()
	h.mu.Unlock()
	return rows
}
func ownIDs(root bool, user string, rows []sessionsrepo.UsageLabelRow) []string {
	if root {
		return nil
	}
	out := []string{}
	for _, r := range rows {
		if r.CreatedBy == user {
			out = append(out, r.ID)
		}
	}
	return out
}
func kindLabel(s sessionsrepo.UsageLabelRow) string {
	if s.Source != nil {
		switch *s.Source {
		case "product-analysis", "product-plan":
			return "product"
		}
		return *s.Source
	}
	return s.Kind
}
func (h *handler) enrich(ctx context.Context, rows []usage.SessionUsage, labels []sessionsrepo.UsageLabelRow) {
	byID := map[string]sessionsrepo.UsageLabelRow{}
	for _, s := range labels {
		byID[s.ID] = s
	}
	names := map[string]string{}
	for i := range rows {
		s, has := byID[rows[i].SessionID]
		if !has {
			continue
		}
		if v := strings.TrimSpace(s.Title); v != "" {
			rows[i].Title = &v
		}
		k := kindLabel(s)
		rows[i].Kind = &k
		if rows[i].Model != "" {
			rows[i].FallbackPriced = !pricing.IsPriced(rows[i].Model)
		}
		name, has := names[s.WorkspaceID]
		if !has {
			ws, e := h.o.Workspaces.Get(ctx, s.WorkspaceID)
			if e != nil {
				continue
			}
			name = ws.Name
			names[s.WorkspaceID] = name
		}
		copy := name
		rows[i].WorkspaceName = &copy
	}
}
func (h *handler) byKind(ctx context.Context, d uint32, otto bool, labels []sessionsrepo.UsageLabelRow, own []string) []usage.FeatureUsage {
	names := map[string]string{}
	for _, s := range labels {
		names[s.ID] = kindLabel(s)
	}
	ids := map[string]bool{}
	for _, id := range own {
		ids[id] = true
	}
	rows, e := h.o.Engine.FeatureUsage(ctx, d, otto, func(t *usage.SessionTotals) string {
		if own != nil && !ids[t.SessionID] {
			return "\x00skip"
		}
		if label, has := names[t.SessionID]; has {
			return label
		}
		if t.WorkspaceID == "external" {
			return "external"
		}
		return "deleted"
	})
	if e != nil {
		return []usage.FeatureUsage{}
	}
	out := []usage.FeatureUsage{}
	for _, r := range rows {
		if r.Feature != "\x00skip" {
			out = append(out, r)
		}
	}
	return out
}
func (h *handler) rollup(w http.ResponseWriter, r *http.Request, a auth.Context, name string) {
	fields := map[string]string{"days": "u32", "otto_only": "bool"}
	if name == "report" {
		fields["sessions_limit"] = "u32"
		fields["include"] = "string"
	}
	q, ok := query(w, r, fields)
	if !ok {
		return
	}
	d := days(q, "days", 30, 3650)
	otto := q["otto_only"] != "false"
	var labels []sessionsrepo.UsageLabelRow
	var summary usage.UsageSummary
	var err error
	if name == "summary" && a.EffectiveUser.IsRoot {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); labels = h.allSessions(r.Context()) }()
		go func() {
			defer wg.Done()
			summary, err = h.o.Engine.SummaryScoped(r.Context(), d, otto, reportmodel.AllScope())
		}()
		wg.Wait()
		if err != nil {
			problem(w, r, err)
			return
		}
		h.enrich(r.Context(), summary.Sessions, labels)
		summary.ByKind = h.byKind(r.Context(), d, otto, labels, nil)
		write(w, r, 200, summary)
		return
	}
	labels = h.allSessions(r.Context())
	own := ownIDs(a.EffectiveUser.IsRoot, a.EffectiveUser.ID, labels)
	scope := reportmodel.AllScope()
	if own != nil {
		otto = true
		scope = reportmodel.SessionsScope(own)
	}
	switch name {
	case "summary":
		summary, err = h.o.Engine.SummaryScoped(r.Context(), d, otto, scope)
		if err != nil {
			problem(w, r, err)
			return
		}
		h.enrich(r.Context(), summary.Sessions, labels)
		summary.ByKind = h.byKind(r.Context(), d, otto, labels, own)
		write(w, r, 200, summary)
	case "by-kind":
		write(w, r, 200, h.byKind(r.Context(), d, otto, labels, own))
	case "report":
		include := false
		for _, v := range strings.Split(q["include"], ",") {
			include = include || strings.TrimSpace(v) == "daily_models"
		}
		out, e := h.o.Engine.ReportWith(r.Context(), d, otto, scope, reportmodel.ReportOptions{SessionsLimit: days(q, "sessions_limit", 100, 1000), DailyModels: include})
		if errors.Is(e, usage.ErrAdvancedReportUnavailable) {
			write(w, r, http.StatusNotImplemented, core.Problem{Code: "feature_disabled", Message: usage.ErrAdvancedReportUnavailable.Error()})
			return
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		h.enrich(r.Context(), out.Sessions, labels)
		write(w, r, 200, out)
	}
}

type workspaceUsage struct {
	Available bool                  `json:"available"`
	Days      uint32                `json:"days"`
	Sessions  []usage.SessionTotals `json:"sessions"`
}

func filterTotals(rows []usage.SessionTotals, visible map[string]bool) []usage.SessionTotals {
	out := []usage.SessionTotals{}
	for _, r := range rows {
		if visible[r.SessionID] {
			out = append(out, r)
		}
	}
	return out
}
func (h *handler) cachedTotals(ctx context.Context, d uint32) ([]usage.SessionTotals, error) {
	h.mu.Lock()
	if h.totalsDays == d && time.Since(h.totalsAt) < 60*time.Second {
		out := append([]usage.SessionTotals{}, h.totals...)
		h.mu.Unlock()
		return out, nil
	}
	h.mu.Unlock()
	rows, e := h.o.Engine.SessionTotals(ctx, d, false)
	if e != nil {
		return nil, e
	}
	h.mu.Lock()
	h.totals = append([]usage.SessionTotals{}, rows...)
	h.totalsAt = time.Now()
	h.totalsDays = d
	h.mu.Unlock()
	return rows, nil
}
func (h *handler) workspace(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	q, ok := query(w, r, map[string]string{"days": "u32"})
	if !ok {
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, id, auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	d := days(q, "days", 30, 365)
	out := workspaceUsage{Days: d, Sessions: []usage.SessionTotals{}}
	if !h.o.Engine.Available() {
		write(w, r, 200, out)
		return
	}
	admin := a.EffectiveUser.IsRoot || h.o.Policy.Workspace(r.Context(), a, id, auth.Admin) == nil
	var owner *string
	if !admin {
		owner = &a.EffectiveUser.ID
	}
	ids, e := h.o.Sessions.VisibleIDs(r.Context(), id, owner)
	if e != nil {
		problem(w, r, e)
		return
	}
	rows, e := h.cachedTotals(r.Context(), d)
	if e != nil {
		problem(w, r, e)
		return
	}
	visible := map[string]bool{}
	for _, id := range ids {
		visible[id] = true
	}
	out.Available = true
	out.Sessions = filterTotals(rows, visible)
	write(w, r, 200, out)
}
