package reportmodel

import (
	"fmt"
	"strings"
)

type UsageScope struct {
	own bool
	ids []string
}

func AllScope() UsageScope { return UsageScope{} }
func SessionsScope(ids []string) UsageScope {
	return UsageScope{own: true, ids: append([]string(nil), ids...)}
}
func (s UsageScope) IsAll() bool { return !s.own }
func (s UsageScope) Label() string {
	if s.own {
		return "own"
	}
	return "all"
}
func (s UsageScope) Filter() string {
	if !s.own {
		return ""
	}
	if len(s.ids) == 0 {
		return "AND 0"
	}
	list := make([]string, len(s.ids))
	for i, id := range s.ids {
		list[i] = "'" + CHString(id) + "'"
	}
	return "AND session_id IN (" + strings.Join(list, ",") + ")"
}
func CHString(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `'`, `\'`)
}
func Since(days uint32) uint32 { return max(days, 1) - 1 }
func WorkspaceFilter(ottoOnly bool) string {
	if ottoOnly {
		return "AND workspace_id != 'external'"
	}
	return ""
}

// Conditions are host-built WHERE bodies, as in source. These builders do not
// authorize a caller, execute a query, fabricate counts, or parse arbitrary SQL.
func GroupedSQL(cond string) string {
	return fmt.Sprintf(`SELECT toString(event_date) AS day, provider, model,
                count() AS events,
                sum(input_tokens) AS input_tokens,
                sum(output_tokens) AS output_tokens,
                sum(cache_read_tokens) AS cache_read_tokens,
                sum(cache_write_tokens) AS cache_write_tokens,
                sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                sum(cost_usd) AS cost_usd
         FROM usage_accounted
         WHERE %s
         GROUP BY event_date, provider, model
         ORDER BY event_date, total_tokens DESC`, cond)
}
func DailyModelsSQL(cond string) string {
	return fmt.Sprintf(`SELECT toString(event_date) AS day, provider, model,
                sum(input_tokens) AS input_tokens,
                sum(output_tokens) AS output_tokens,
                sum(cache_read_tokens) AS cache_read_tokens,
                sum(cache_write_tokens) AS cache_write_tokens,
                sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                round(sum(cost_usd), 6) AS cost_usd
         FROM usage_accounted
         WHERE %s
         GROUP BY event_date, provider, model
         ORDER BY event_date, total_tokens DESC`, cond)
}
func SessionTotalsSQL(days uint32, ottoOnly bool) string {
	return fmt.Sprintf(`SELECT session_id,
                    any(workspace_id) AS workspace_id,
                    any(provider) AS provider,
                    count() AS events,
                    sum(input_tokens) AS input_tokens,
                    sum(output_tokens) AS output_tokens,
                    sum(cache_read_tokens) AS cache_read_tokens,
                    sum(cache_write_tokens) AS cache_write_tokens,
                    sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                    round(sum(cost_usd), 6) AS cost_usd,
                    topK(1)(model)[1] AS model,
                    toString(max(ts)) AS last_active
             FROM usage_accounted
             WHERE event_date >= today() - %d %s
             GROUP BY session_id`, Since(days), WorkspaceFilter(ottoOnly))
}
