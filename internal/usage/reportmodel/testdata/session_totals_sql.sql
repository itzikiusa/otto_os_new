SELECT session_id,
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
             WHERE event_date >= today() - {since} {ws}
             GROUP BY session_id