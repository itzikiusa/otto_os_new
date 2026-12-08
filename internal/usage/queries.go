package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
	"strconv"
	"strings"
)

type AttributionDimension = reportmodel.AttributionDimension
type AttributionRow = reportmodel.AttributionRow
type ForecastReq = reportmodel.ForecastReq
type ForecastResp = reportmodel.ForecastResp

func (e *Engine) DailyModelRange(ctx context.Context, since, until string) ([]DailyModelUsage, error) {
	ch := e.chRead(ctx)
	if ch == nil {
		return nil, offline()
	}
	cond := fmt.Sprintf("event_date BETWEEN toDate('%s') AND toDate('%s')", reportmodel.CHString(since), reportmodel.CHString(until))
	rows, err := ch.queryValues(ctx, reportmodel.DailyModelsSQL(cond))
	if err != nil {
		return nil, err
	}
	return decodeUsageRows[DailyModelUsage](rows)
}
func (e *Engine) SessionUsage(ctx context.Context, days, limit uint32, ottoOnly bool) ([]SessionUsage, error) {
	cond := fmt.Sprintf("event_date >= today() - %d %s", reportmodel.Since(days), reportmodel.WorkspaceFilter(ottoOnly))
	return engineRows[SessionUsage](ctx, e, sessionsSQL(cond, max(limit, 1), false))
}
func (e *Engine) Attribution(ctx context.Context, dimension AttributionDimension, days uint32) ([]AttributionRow, error) {
	col := dimension.Column()
	if col == "" {
		return nil, internal("invalid attribution dimension", nil)
	}
	query := fmt.Sprintf(`SELECT %s AS key,
                    round(sum(cost_usd), 6) AS cost,
                    sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS tokens,
                    uniqExact(session_id) AS sessions
             FROM usage_accounted
             WHERE event_date >= today() - %d
               AND %s != ''
             GROUP BY %s
             ORDER BY cost DESC, tokens DESC`, col, reportmodel.Since(days), col, col)
	return engineRows[AttributionRow](ctx, e, query)
}
func (e *Engine) SessionTotalsFor(ctx context.Context, id string, since *chronotime.Time) *SessionTotals {
	return e.sessionTotalsFor(ctx, id, since, false)
}
func (e *Engine) SessionTotalsForBackground(ctx context.Context, id string, since *chronotime.Time) *SessionTotals {
	return e.sessionTotalsFor(ctx, id, since, true)
}
func (e *Engine) sessionTotalsFor(ctx context.Context, id string, since *chronotime.Time, background bool) *SessionTotals {
	sid := reportmodel.CHString(id)
	clause := ""
	if since != nil {
		parts := strings.SplitN(since.RFC3339(), "T", 2)
		text := parts[0] + " " + parts[1][:8] + fmt.Sprintf(".%03d", since.Nanosecond()%1000000000/1000000)
		clause = fmt.Sprintf(" AND ts >= toDateTime64('%s', 3, 'UTC')", text)
	}
	query := fmt.Sprintf(`SELECT '%s' AS session_id,
                        any(workspace_id) AS workspace_id,
                        any(provider) AS provider,
                        count() AS events,
                        sum(input_tokens) AS input_tokens,
                        sum(output_tokens) AS output_tokens,
                        sum(cache_read_tokens) AS cache_read_tokens,
                        sum(cache_write_tokens) AS cache_write_tokens,
                        sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                        round(sum(cost_usd), 6) AS cost_usd
                 FROM usage_accounted
                 WHERE session_id = '%s'%s`, sid, sid, clause)
	var rows []SessionTotals
	var err error
	if background {
		ch := e.ClickHouse()
		if ch == nil {
			return nil
		}
		e.FlushLegacy(ctx, true)
		raw, ran, queryErr := ch.queryValuesBackground(ctx, query, true)
		if queryErr != nil || !ran {
			return nil
		}
		rows, err = decodeUsageRows[SessionTotals](raw)
	} else {
		rows, err = engineRows[SessionTotals](ctx, e, query)
	}
	if err != nil {
		return nil
	}
	for _, row := range rows {
		if row.Events > 0 {
			return &row
		}
	}
	return nil
}
func (e *Engine) SessionTotalsForIDs(ctx context.Context, ids []string) ([]SessionTotals, bool) {
	if len(ids) == 0 {
		return []SessionTotals{}, true
	}
	if len(ids) > 500 {
		return nil, false
	}
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = "'" + reportmodel.CHString(id) + "'"
	}
	query := fmt.Sprintf(`SELECT session_id, any(workspace_id) AS workspace_id, any(provider) AS provider,
                count() AS events, sum(input_tokens) AS input_tokens,
                sum(output_tokens) AS output_tokens, sum(cache_read_tokens) AS cache_read_tokens,
                sum(cache_write_tokens) AS cache_write_tokens,
                sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                round(sum(cost_usd), 6) AS cost_usd
             FROM usage_accounted WHERE session_id IN (%s) GROUP BY session_id`, strings.Join(quoted, ","))
	rows, err := engineRows[SessionTotals](ctx, e, query)
	return rows, err == nil
}
func (e *Engine) dominantModel(ctx context.Context, provider string) *string {
	ch := e.chRead(ctx)
	if ch == nil {
		return nil
	}
	query := fmt.Sprintf(`SELECT model, count() AS n
                 FROM usage_accounted
                 WHERE event_date >= today() - 29
                   AND provider = '%s'
                   AND model != ''
                 GROUP BY model
                 ORDER BY n DESC
                 LIMIT 1`, reportmodel.CHString(provider))
	rows, err := ch.QueryRows(ctx, query)
	if err != nil || len(rows) == 0 {
		return nil
	}
	if row, ok := rows[0].(map[string]any); ok {
		if name, ok := row["model"].(string); ok && name != "" {
			return &name
		}
	}
	return nil
}
func sourceAsU64(v any) uint64 {
	n, ok := v.(json.Number)
	if !ok || strings.ContainsAny(string(n), ".eE-") {
		return 0
	}
	out, _ := strconv.ParseUint(string(n), 10, 64)
	return out
}
func sourceAsF64(v any) float64 {
	n, ok := v.(json.Number)
	if !ok {
		return 0
	}
	out, _ := strconv.ParseFloat(string(n), 64)
	return out
}
func (e *Engine) Forecast(ctx context.Context, req ForecastReq) ForecastResp {
	if req.EstTokens != nil && *req.EstTokens > 0 {
		est := *req.EstTokens
		half := est / 2
		model := req.Provider
		if dominant := e.dominantModel(ctx, req.Provider); dominant != nil {
			model = *dominant
		}
		return ForecastResp{ProjectedCostUSD: pricing.EstimateCost(model, half, half, 0, 0), Basis: fmt.Sprintf("priced %d estimated tokens (%d in / %d out) at %s rates", est, half, half, model)}
	}
	ch := e.chRead(ctx)
	if ch == nil {
		return ForecastResp{Basis: "usage engine not available"}
	}
	feature, provider := reportmodel.CHString(req.Feature), reportmodel.CHString(req.Provider)
	inner := fmt.Sprintf(`SELECT session_id,
                    round(sum(cost_usd), 6) AS sess_cost,
                    sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS sess_tokens
             FROM usage_accounted
             WHERE event_date >= today() - 29
               AND origin = '%s'
               AND provider = '%s'
             GROUP BY session_id
             HAVING count() > 0`, feature, provider)
	query := fmt.Sprintf(`SELECT count() AS n,
                    avg(sess_cost) AS mean_cost,
                    avg(sess_tokens) AS mean_tokens
             FROM (%s) AS s`, inner)
	rows, err := ch.QueryRows(ctx, query)
	if err != nil {
		slog.Warn("usage: forecast query failed", "error", err)
		return ForecastResp{Basis: "forecast query failed"}
	}
	var n uint64
	var cost, tokens float64
	if len(rows) > 0 {
		if row, ok := rows[0].(map[string]any); ok {
			n = sourceAsU64(row["n"])
			cost = sourceAsF64(row["mean_cost"])
			tokens = sourceAsF64(row["mean_tokens"])
		}
	}
	if n == 0 || cost == 0 {
		return ForecastResp{Basis: fmt.Sprintf("no recent %s/%s runs in the last 30 days to base a forecast on", feature, provider)}
	}
	return ForecastResp{ProjectedCostUSD: reportmodel.Round6(cost), Basis: fmt.Sprintf("average of %d %s/%s sessions over last 30d (mean %.0f tokens, mean $%.4f each)", n, feature, provider, tokens, cost)}
}

func (e *Engine) ProviderUsage(ctx context.Context, days uint32, ottoOnly bool) ([]ProviderUsage, error) {
	query := fmt.Sprintf(`SELECT provider,
                    count() AS events,
                    sum(input_tokens) AS input_tokens,
                    sum(output_tokens) AS output_tokens,
                    sum(cache_read_tokens) AS cache_read_tokens,
                    sum(cache_write_tokens) AS cache_write_tokens,
                    sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                    round(sum(cost_usd), 6) AS cost_usd
             FROM usage_accounted
             WHERE event_date >= today() - %d %s
             GROUP BY provider
             ORDER BY total_tokens DESC, events DESC`, reportmodel.Since(days), reportmodel.WorkspaceFilter(ottoOnly))
	return engineRows[ProviderUsage](ctx, e, query)
}
func (e *Engine) DailyUsage(ctx context.Context, days uint32, ottoOnly bool) ([]DailyUsage, error) {
	query := fmt.Sprintf(`SELECT toString(event_date) AS day,
                    count() AS events,
                    sum(input_tokens) AS input_tokens,
                    sum(output_tokens) AS output_tokens,
                    sum(cache_read_tokens) AS cache_read_tokens,
                    sum(cache_write_tokens) AS cache_write_tokens,
                    sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                    round(sum(cost_usd), 6) AS cost_usd
             FROM usage_accounted
             WHERE event_date >= today() - %d %s
             GROUP BY event_date
             ORDER BY event_date`, reportmodel.Since(days), reportmodel.WorkspaceFilter(ottoOnly))
	return engineRows[DailyUsage](ctx, e, query)
}
