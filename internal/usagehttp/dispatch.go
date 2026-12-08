package usagehttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/usage"
	"otto/internal/usage/budget"
	"otto/internal/usage/model"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
	"strconv"
	"strings"
)

func (h *handler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, name, id string) {
	ctx := r.Context()
	switch name {
	case "status":
		v := h.o.Engine.Status(ctx)
		if !a.EffectiveUser.IsRoot {
			v.Binary = nil
			v.Version = nil
			v.DataDir = ""
			v.UsageRows = 0
			v.MetricRows = 0
			v.DiskBytes = 0
		}
		write(w, r, 200, v)
	case "summary", "report", "by-kind":
		h.rollup(w, r, a, name)
	case "session":
		s, e := h.o.Manager.Get(ctx, id)
		if e == nil {
			e = h.o.Policy.Workspace(ctx, a, s.WorkspaceID, auth.Viewer)
		}
		if e == nil {
			e = h.o.Policy.Session(ctx, a, s)
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		if !h.o.Engine.Available() {
			write(w, r, 200, nil)
			return
		}
		write(w, r, 200, h.o.Engine.SessionTotalsFor(ctx, id, nil))
	case "workspace":
		h.workspace(w, r, a, id)
	case "metrics":
		q, ok := query(w, r, map[string]string{"minutes": "u32"})
		if !ok || !root(w, r, a) {
			return
		}
		v, e := h.o.Engine.Metrics(ctx, days(q, "minutes", 60, 43200))
		respond(w, r, v, e)
	case "attribution":
		q, ok := query(w, r, map[string]string{"days": "u32", "by": "string"})
		if !ok || !root(w, r, a) {
			return
		}
		dim, valid := reportmodel.ParseAttributionDimension(q["by"])
		if !valid {
			dim = reportmodel.Origin
		}
		v, e := h.o.Engine.Attribution(ctx, dim, days(q, "days", 30, 3650))
		respond(w, r, v, e)
	case "forecast":
		m, ok := httpjson.Decode(w, r, forecastSchema)
		if !ok || !root(w, r, a) {
			return
		}
		req := usage.ForecastReq{Feature: stringValue(m, "feature"), Provider: stringValue(m, "provider")}
		if present(m, "est_tokens") {
			n := number[uint64](m, "est_tokens")
			req.EstTokens = &n
		}
		write(w, r, 200, h.o.Engine.Forecast(ctx, req))
	case "ccusage-check":
		m, ok := httpjson.OptionalDecode(w, r, ccSchema)
		if !ok || !root(w, r, a) {
			return
		}
		d := uint32(7)
		if present(m, "days") {
			d = number[uint32](m, "days")
		}
		write(w, r, 200, h.o.Engine.CcusageCheck(ctx, d))
	case "config":
		m, ok := httpjson.Decode(w, r, configSchema)
		if !ok || !root(w, r, a) {
			return
		}
		cfg := h.loadConfig(r)
		if v := httpjson.BoolField(m, "enabled"); v != nil {
			cfg.Enabled = *v
		}
		if present(m, "retention_days") {
			cfg.RetentionDays = max(uint32(1), min(number[uint32](m, "retention_days"), uint32(3650)))
		}
		if present(m, "metrics_interval_secs") {
			cfg.MetricsIntervalSecs = max(uint64(5), min(number[uint64](m, "metrics_interval_secs"), uint64(3600)))
		}
		if v := httpjson.StringField(m, "clickhouse_path"); v != nil {
			cfg.ClickHousePath = v
			if strings.TrimSpace(*v) == "" {
				cfg.ClickHousePath = nil
			}
		}
		if e := h.saveConfig(r, cfg); e != nil {
			problem(w, r, e)
			return
		}
		_ = h.o.Engine.Reinit(ctx, cfg)
		h.o.Engine.SetMetricsInterval(cfg.MetricsIntervalSecs)
		_ = h.o.Engine.SetRetention(ctx, cfg.RetentionDays)
		write(w, r, 200, h.o.Engine.Status(ctx))
	case "install":
		if !root(w, r, a) {
			return
		}
		_, e := h.o.Engine.InstallClickHouseWithState(ctx, usage.NewSettingsManagedState(h.o.Settings))
		if e != nil {
			problem(w, r, e)
			return
		}
		cfg := h.o.Engine.Config()
		_ = h.o.Engine.SetRetention(ctx, cfg.RetentionDays)
		write(w, r, 200, h.o.Engine.Status(ctx))
	case "budgets":
		var cfg budget.Config
		if r.Method == "PUT" {
			var ok bool
			cfg, ok = decodeBudget(w, r)
			if !ok || !root(w, r, a) {
				return
			}
			cfg.WindowDays = budget.BudgetWindow(cfg)
			if e := h.o.Budgets.SaveConfig(ctx, cfg); e != nil {
				problem(w, r, e)
				return
			}
		} else {
			if !root(w, r, a) {
				return
			}
			var e error
			cfg, e = h.o.Budgets.TryConfig(ctx)
			if e != nil {
				problem(w, r, e)
				return
			}
		}
		write(w, r, 200, h.o.Budgets.Status(ctx, cfg))
	}
}
func (h *handler) loadConfig(r *http.Request) usage.Config {
	raw, e := h.o.Settings.Get(r.Context(), "usage")
	if e != nil {
		return usage.DefaultConfig()
	}
	return usage.ConfigFromJSON(raw)
}
func (h *handler) saveConfig(r *http.Request, cfg usage.Config) error {
	raw, e := json.Marshal(cfg)
	if e != nil {
		return e
	}
	return h.o.Settings.Put(r.Context(), "usage", raw)
}
func (h *handler) ingest(w http.ResponseWriter, r *http.Request) {
	m, ok := httpjson.Decode(w, r, ingestSchema)
	if !ok {
		return
	}
	sid := headerText(r.Header.Get("X-Otto-Session"))
	if sid == "" || !h.o.Manager.VerifyIngestToken(sid, headerText(r.Header.Get("X-Otto-Token"))) {
		w.WriteHeader(204)
		return
	}
	s, e := h.o.Manager.Get(r.Context(), sid)
	if e != nil {
		w.WriteHeader(204)
		return
	}
	row := model.Event{WorkspaceID: s.WorkspaceID, SessionID: s.ID, Provider: s.Provider, Model: stringValue(m, "model"), Kind: stringValue(m, "kind"), InputTokens: number[uint64](m, "input_tokens"), OutputTokens: number[uint64](m, "output_tokens"), CacheReadTokens: number[uint64](m, "cache_read_tokens"), CacheWriteTokens: number[uint64](m, "cache_write_tokens"), CostUSD: number[float64](m, "cost_usd"), DurationMS: number[uint64](m, "duration_ms")}
	if row.Kind == "" {
		row.Kind = "completion"
	}
	if row.CostUSD <= 0 {
		row.CostUSD = pricing.EstimateCost(row.Model, row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens)
	}
	work := usage.WorkFromMeta(s.Meta)
	put := func(v *string, p *string) {
		if v != nil {
			*p = *v
		}
	}
	put(work.RepoID, &row.RepoID)
	put(work.Branch, &row.Branch)
	if work.PRNumber != nil {
		row.PRNumber = strconv.FormatInt(*work.PRNumber, 10)
	}
	put(work.StoryID, &row.StoryID)
	put(work.SwarmTaskID, &row.SwarmTaskID)
	put(work.WorkflowID, &row.WorkflowID)
	put(work.Channel, &row.Channel)
	put(work.ReviewID, &row.ReviewID)
	put(work.Origin, &row.Origin)
	if row.Origin == "" {
		row.Origin = "ingest"
	}
	h.o.Engine.Record(row)
	w.WriteHeader(204)
}

// http::HeaderValue::to_str accepts visible ASCII and tab; obs-text is opaque.
func headerText(s string) string {
	for i := 0; i < len(s); i++ {
		if (s[i] < 32 || s[i] >= 127) && s[i] != 9 {
			return ""
		}
	}
	return s
}
