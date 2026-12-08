SELECT toString(event_date) AS day, provider, model,
                count() AS events,
                sum(input_tokens) AS input_tokens,
                sum(output_tokens) AS output_tokens,
                sum(cache_read_tokens) AS cache_read_tokens,
                sum(cache_write_tokens) AS cache_write_tokens,
                sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                sum(cost_usd) AS cost_usd
         FROM usage_accounted
         WHERE {cond}
         GROUP BY event_date, provider, model
         ORDER BY event_date, total_tokens DESC