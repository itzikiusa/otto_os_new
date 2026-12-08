SELECT g, {b_utc} AS t, {v} AS v FROM (
                   SELECT {g_expr} AS g, {b} AS b, req, err, lat_sum, lat_cnt
                   FROM {table} WHERE {time}{filter}
                 ) GROUP BY g, b ORDER BY g, b