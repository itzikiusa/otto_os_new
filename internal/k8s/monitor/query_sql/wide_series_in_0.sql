SELECT g, {b_utc} AS t, sum(v) AS v FROM (
                   SELECT {g_expr} AS g, {b} AS b, {cols}, {v} AS v
                   FROM {table} WHERE {time}{filter}
                   GROUP BY g, b, {cols}
                 ) GROUP BY g, b ORDER BY g, b